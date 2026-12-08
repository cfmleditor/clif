package unresolved

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/vfs"
)

// TestLintCheckerMatchesScan: the lint rule UNRESOLVED reports, for a file,
// exactly the calls `clif unresolved` reports for it, with the known-issues
// report's message, at the column of the method called. Suppressions are not
// applied here: the lint engine applies them.
func TestLintCheckerMatchesScan(t *testing.T) {
	dir := t.TempDir()
	service := filepath.Join(dir, "Service.cfc")
	caller := filepath.Join(dir, "Caller.cfc")

	src := `component {
	function go() {
		var svc = new Service();
		svc.run();
		svc.missing();
		// @CFLintIgnore UNRESOLVED
		svc.silenced();
		nowhere.call();
		var gone = new NoSuchThing();
	}
}
`

	for path, content := range map[string]string{service: `component { function run() {} }`, caller: src} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	files := []string{caller, service}
	opt := &Options{WorkspaceFolders: []string{dir}, InferArgs: true, NoSuppress: true}

	rep := Scan(vfs.OS{}, files, []string{caller}, opt)

	var want []string

	for i := range rep.Calls {
		c := &rep.Calls[i]
		want = append(want, c.CallText()+" ("+c.Reason+")")
	}

	if len(want) < 2 {
		t.Fatalf("fixture: want at least 2 unresolved calls, got %v", want)
	}

	built := 0
	check := LintChecker(func() (*resolve.Resolver, *Options) {
		built++

		return NewResolver(vfs.OS{}, files, &Options{WorkspaceFolders: []string{dir}, InferArgs: true}), &Options{}
	})

	findings := check(caller, []byte(src))

	var got []string

	for _, f := range findings {
		got = append(got, f.Message)

		if f.Message == want[0] && (f.Line != 5 || f.Column != 7) {
			t.Errorf("%s at %d:%d, want 5:7", f.Message, f.Line, f.Column)
		}
	}

	slices.Sort(got)
	slices.Sort(want)

	if !slices.Equal(got, want) {
		t.Errorf("lint findings:\n  %v\nwant clif unresolved's:\n  %v", got, want)
	}

	if built != 1 {
		t.Errorf("builder called %d times, want 1", built)
	}
}
