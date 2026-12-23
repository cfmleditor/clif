package lint

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/testutil"
	"github.com/cfmleditor/clif/internal/vfs"
)

// skipUntilCloseTag used to lowercase body[from:] on every <cfscript> block,
// making XSS_WRONG_ENCODING_CONTEXT quadratic in the number of script blocks.
func TestXSSWrongEncodingContextScalesLinearlyWithCFScriptBlocks(t *testing.T) {
	makeDoc := func(n int) []byte {
		var b strings.Builder

		b.WriteString("<cfoutput>#encodeForHTML(url.x)#</cfoutput>\n")

		for range n {
			b.WriteString("<cfscript>a = 1;</cfscript>\n")
		}

		return []byte(b.String())
	}

	small := makeDoc(400)
	large := makeDoc(3200)

	run := func(src []byte) {
		fc := &FileContext{Path: "page.cfm", Content: src}
		defer fc.Close()

		_ = checkXSSWrongEncodingContext(fc)
	}

	testutil.AssertCostRatio(t, "XSS_WRONG_ENCODING_CONTEXT, 8x <cfscript> blocks", 24, func() (float64, float64) {
		return testutil.NsPerRun(func() { run(small) }), testutil.NsPerRun(func() { run(large) })
	})
}

// scanAttrValueForXSS used to lowercase val[i:] on every '<' inside an HTML
// attribute value just to test for <cfoutput>/<\/cfoutput>.
func TestXSSWrongEncodingContextScalesLinearlyWithAttrAngleBrackets(t *testing.T) {
	makeDoc := func(n int) []byte {
		return []byte(`<cfoutput><div data-x="` + strings.Repeat("a<b", n) + `#encodeForHTMLAttribute(url.x)#"></div></cfoutput>`)
	}

	small := makeDoc(500)
	large := makeDoc(4000)

	run := func(src []byte) {
		fc := &FileContext{Path: "page.cfm", Content: src}
		defer fc.Close()

		_ = checkXSSWrongEncodingContext(fc)
	}

	testutil.AssertCostRatio(t, "XSS_WRONG_ENCODING_CONTEXT, 8x '<' in attribute", 24, func() (float64, float64) {
		return testutil.NsPerRun(func() { run(small) }), testutil.NsPerRun(func() { run(large) })
	})
}

type countingReadFS struct {
	vfs.FS
	target string
	reads  atomic.Int64
}

func (c *countingReadFS) ReadFile(path string) ([]byte, error) {
	if strings.EqualFold(filepath.Clean(path), filepath.Clean(c.target)) {
		c.reads.Add(1)
	}

	return c.FS.ReadFile(path)
}

// Batch linting a ColdBox workspace with CSRF_MISSING_TOKEN enabled must read
// config/ColdBox.cfc once per run, not once per handler file, and a later run
// must see edits to ColdBox.cfc immediately.
func TestCSRFConfigLookupCachedPerRun(t *testing.T) {
	root := t.TempDir()
	cfgDir := filepath.Join(root, "config")
	handlersDir := filepath.Join(root, "handlers")

	for _, d := range []string{cfgDir, handlersDir} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}

	cbPath := filepath.Join(cfgDir, "ColdBox.cfc")
	cbEnabled := "component {\n\tfunction configure() {\n\t\tmoduleSettings = { cbcsrf: { enableAutoVerifier: true } };\n\t}\n}\n"

	if err := os.WriteFile(cbPath, []byte(cbEnabled), 0o600); err != nil {
		t.Fatal(err)
	}

	handlerSrc := "component {\n\tthis.allowedMethods = { save: \"POST\" };\n\tfunction save(event, rc, prc) {\n\t\tqueryExecute(\"UPDATE users SET name = 'a' WHERE id = 1\");\n\t}\n}\n"

	nFiles := max(runtime.GOMAXPROCS(0)*3, 20)

	files := make([]string, 0, nFiles)
	for i := range nFiles {
		p := filepath.Join(handlersDir, fmt.Sprintf("H%02d.cfc", i))
		if err := os.WriteFile(p, []byte(handlerSrc), 0o600); err != nil {
			t.Fatal(err)
		}

		files = append(files, p)
	}

	fsys := &countingReadFS{FS: vfs.OS{}, target: cbPath}
	res := resolve.NewResolver(fsys, index.New(), &resolve.Settings{WorkspaceFolders: []string{root}})

	runner := NewNativeRunner(DefaultRegistry, "", "test")
	runner.SetResolver(res)
	runner.SetAudit([]string{"CSRF_MISSING_TOKEN"}, false)

	run1, err := runner.Lint(context.Background(), files)
	if err != nil {
		t.Fatal(err)
	}

	if len(run1.Issues) != 0 {
		t.Fatalf("expected 0 CSRF issues when enableAutoVerifier=true, got %d", len(run1.Issues))
	}

	// Parallel workers may race on the first probe, so reads must be bounded
	// by GOMAXPROCS (strictly 1 on a single worker), far below nFiles.
	if got := fsys.reads.Load(); got > int64(max(runtime.GOMAXPROCS(0), 1)) {
		t.Fatalf("ColdBox.cfc read %d times across %d files; expected run-scoped caching", got, len(files))
	}

	// Editing ColdBox.cfc to turn off enableAutoVerifier must be picked up by
	// the next run on the same resolver (no stale cross-run cache).
	cbDisabled := "component {\n\tfunction configure() {\n\t\tmoduleSettings = { cbcsrf: { enableAutoVerifier: false } };\n\t}\n}\n"
	if err := os.WriteFile(cbPath, []byte(cbDisabled), 0o600); err != nil {
		t.Fatal(err)
	}

	run2, err := runner.Lint(context.Background(), files[:1])
	if err != nil {
		t.Fatal(err)
	}

	if len(run2.Issues) == 0 {
		t.Fatal("expected CSRF issue after enableAutoVerifier changed to false")
	}
}

func TestQueryParamAllowLineExpressionCachesRegex(t *testing.T) {
	t.Run("static template", func(t *testing.T) {
		rc := &RCConfig{
			Parameters: map[string]any{
				"QueryParamChecker.allowLineExpression": `--\s*safe`,
			},
		}

		m := newQueryParamMatcher(&FileContext{RC: rc})
		if m.allowLineRe == nil || m.allowLineTm != "" {
			t.Fatalf("static template should precompile into allowLineRe (re=%v, tm=%q)", m.allowLineRe, m.allowLineTm)
		}

		if !m.allowed("id", "WHERE id = #id# -- safe") {
			t.Fatal("expected static allowLineExpression to match")
		}

		if m.allowed("id", "WHERE id = #id#") {
			t.Fatal("expected non-matching line to return false")
		}
	})

	t.Run("variable template", func(t *testing.T) {
		rc := &RCConfig{
			Parameters: map[string]any{
				"QueryParamChecker.allowLineExpression": `ORDER BY\s+#${variable}#`,
			},
		}

		m := newQueryParamMatcher(&FileContext{RC: rc})
		if !m.allowed("sortCol", "ORDER BY #sortCol#") {
			t.Fatal("expected variable allowLineExpression to match")
		}

		first := m.allowLineCache["sortCol"]
		if first == nil {
			t.Fatal("expected compiled regex to be cached for sortCol")
		}

		if !m.allowed("sortCol", "ORDER BY #sortCol# DESC") {
			t.Fatal("expected cached regex to match on second call")
		}

		if m.allowLineCache["sortCol"] != first {
			t.Fatal("expected second call to reuse the cached *regexp.Regexp")
		}
	})
}
