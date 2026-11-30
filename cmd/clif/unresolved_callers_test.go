package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/unresolved"
	"github.com/cfmleditor/clif/internal/vfs"
)

// TestAnArgumentIsTypedByCallersUnderAnotherConfig: an untyped argument is
// what every caller passes it, and a caller may sit under another
// application's .clif.json. Each config's resolver filled a caller index of
// its own while indexing, so the scan never saw a caller the other config
// indexed and reported the argument as having no component ref, while
// explain, reading the whole workspace under one config, typed it.
func TestAnArgumentIsTypedByCallersUnderAnotherConfig(t *testing.T) {
	root := t.TempDir()

	for name, content := range map[string]string{
		".clif.json":     `{"workspaceName":"mono","mappings":{"/lib":"lib"}}`,
		"app/.clif.json": `{"workspaceName":"app","mappings":{"/lib":"../lib"}}`,
		"lib/Table.cfc":  `component { function clearRows() {} }`,
		"lib/Sheet.cfc":  `component { function clearRows() {} }`,
		"lib/Report.cfc": "component {\n function render( grid ) {\n  arguments.grid.clearRows();\n }\n}",
		"app/Page.cfc":   "component {\n function go() {\n  var report = new lib.Report();\n  report.render( new lib.Table() );\n }\n}",
		"app/Unused.cfc": `component {}`,
	} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	files := []string{
		filepath.Join(root, "app", "Page.cfc"),
		filepath.Join(root, "app", "Unused.cfc"),
		filepath.Join(root, "lib", "Report.cfc"),
		filepath.Join(root, "lib", "Sheet.cfc"),
		filepath.Join(root, "lib", "Table.cfc"),
	}
	target := []string{filepath.Join(root, "lib", "Report.cfc")}

	for _, oneConfig := range []bool{true, false} {
		opt := unresolvedOptions(nil, []string{root}, &unresolvedFlags{oneConfig: oneConfig})
		if !oneConfig {
			opt.ResolverFor = perFileResolver(nil)
		}

		rep := unresolved.Scan(vfs.OS{}, files, target, opt)
		if len(rep.Calls) != 0 || len(rep.Rules) != 0 {
			t.Errorf("oneConfig=%v: unresolved %+v, set aside by %v; want the argument typed by its caller", oneConfig, rep.Calls, rep.Rules)
		}
	}
}

// TestExplainReadsAFileUnderItsOwnConfig: explain builds its resolver as the
// report does, and the report reads each file under its own nearest config.
// explain read every file under the config above --root, so a call another
// config's componentResolvers type was explained as unresolved while the
// report counted it resolved.
func TestExplainReadsAFileUnderItsOwnConfig(t *testing.T) {
	root := t.TempDir()

	for name, content := range map[string]string{
		".clif.json":      `{"workspaceName":"mono"}`,
		"app2/.clif.json": `{"workspaceName":"app2","componentResolvers":[{"match":"svc","resolve":"app2.Svc","prefix":"svc","anchored":true}]}`,
		"app2/Svc.cfc":    `component { function run() {} }`,
		"app2/Page.cfc":   "component {\n function go() {\n  svc.run();\n }\n}",
	} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	page := filepath.Join(root, "app2", "Page.cfc")

	content, err := os.ReadFile(page)
	if err != nil {
		t.Fatal(err)
	}

	env := newExplainEnv(root, true, &unresolvedFlags{})

	var out strings.Builder
	if !env.explain(&out, page, string(content), 3, "run") {
		t.Fatal("no call found on line 3")
	}

	if !strings.Contains(out.String(), "report: counted as resolved") {
		t.Errorf("explain under the root's config, not the file's:\n%s", out.String())
	}
}
