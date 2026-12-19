package lint

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"
	"weak"

	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/vfs"
)

// A rule that panics is reported as a finding and the rest of the run goes on:
// on a worker goroutine nothing else recovered it, and the process ended.
func TestAPanickingRuleIsReportedNotFatal(t *testing.T) {
	found := func(*FileContext) []report.Issue {
		return []report.Issue{{Message: "found", Locations: []report.Location{{Line: 1, Column: 1}}}}
	}
	boom := func(*FileContext) []report.Issue { panic("rule bug") }

	reg := NewRegistry()
	reg.Register(Rule{Code: "ZZ_BOOM", DefaultSeverity: "INFO", Check: boom})
	reg.Register(Rule{Code: "ZZ_FINE", DefaultSeverity: "INFO", Check: found})
	reg.Register(Rule{Code: "ZZ_BOOM_AFTER", DefaultSeverity: "INFO", Check: boom, PostPass: true})

	run, err := NewNativeRunner(reg, "", "test").LintContent(context.Background(), []report.Source{
		{Path: "a.cfm", Content: []byte("<cfset x = 1>")},
		{Path: "b.cfm", Content: []byte("<cfset y = 1>")},
	})
	if err != nil {
		t.Fatal(err)
	}

	var got []string

	fine := 0

	for _, i := range run.Issues {
		if i.ID == "ZZ_FINE" {
			fine++

			continue
		}

		if i.ID != PluginErrorCode || i.Severity != "ERROR" || len(i.Raw) == 0 || !strings.Contains(i.Message, "rule bug") {
			t.Errorf("unexpected finding %+v", i.Issue)
		}

		got = append(got, i.Locations[0].File+" "+strings.Fields(i.Message)[5])
	}

	want := []string{"a.cfm ZZ_BOOM", "a.cfm ZZ_BOOM_AFTER", "b.cfm ZZ_BOOM", "b.cfm ZZ_BOOM_AFTER"}

	slices.Sort(got)

	if !slices.Equal(got, want) {
		t.Errorf("findings %q, want %q", got, want)
	}

	if fine != 2 {
		t.Errorf("the rule beside the failing one reported %d times, want 2", fine)
	}

	if run.TotalFiles != 2 {
		t.Errorf("linted %d files, want 2", run.TotalFiles)
	}
}

// What a lint caches about a resolver goes when the resolver does: package
// maps keyed by resolver held every one a report had ever linted with.
func TestALintedResolverIsFreed(t *testing.T) {
	gone := func() weak.Pointer[resolve.Resolver] {
		res := &resolve.Resolver{FS: vfs.OS{}, Index: index.New()}
		requestParamIndexFor(res, t.TempDir()+"/a.cfm")
		templateNames(res, "includer", "a.cfm", []byte("x"), func() []string { return []string{"x"} })

		return weak.Make(res)
	}()

	for range 50 {
		runtime.GC()

		if gone.Value() == nil {
			return
		}

		time.Sleep(10 * time.Millisecond)
	}

	t.Error("the resolver is still held")
}

// The names a lint keeps from a file are copies: a slice of the file's text
// keeps all of it, and an editor kept 70MB of source for a few thousand names.
func TestLintCachesDoNotKeepFileText(t *testing.T) {
	dir := t.TempDir()
	page := filepath.Join(dir, "a.cfm")
	text := "<a href=\"b.cfm?id=1\">b</a>\n<!--- " + strings.Repeat("x", 8<<20) + " --->\n"

	if err := os.WriteFile(page, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}

	res := &resolve.Resolver{FS: vfs.OS{}, Index: index.New(), WorkspaceFolders: []string{dir}}

	heap := func() int64 {
		var m runtime.MemStats

		runtime.GC()
		runtime.GC()
		runtime.ReadMemStats(&m)

		return int64(m.HeapAlloc)
	}

	before := heap()
	idx := requestParamIndexFor(res, page)

	if grew := heap() - before; grew > 4<<20 {
		t.Errorf("the request index keeps %d bytes of an %d byte file", grew, len(text))
	}

	if !idx.forPage("b.cfm")["id"] {
		t.Fatal("the link was not indexed")
	}

	source := strings.Repeat("name ", 4)
	names := templateNames(res, "includer", page, []byte(source), func() []string { return []string{source[:4]} })

	if unsafe.StringData(names[0]) == unsafe.StringData(source) {
		t.Error("a cached name is a slice of the template's text")
	}

	runtime.KeepAlive(res)
}
