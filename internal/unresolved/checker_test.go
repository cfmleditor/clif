package unresolved

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/cfmleditor/clif/internal/lint"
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
		if f.Pending != nil && !f.Pending() {
			continue
		}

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

// TestLintUnresolvedDefersCountRulesUntilBatchFinishes: a count-based rule
// (sharedMember) must be settled after every file in the batch has finished
// scanning, not per-file mid-scan while other files are still lazily indexing
// referenced components into the shared index.
func TestLintUnresolvedDefersCountRulesUntilBatchFinishes(t *testing.T) {
	dir := t.TempDir()
	extDir := t.TempDir()

	// Five components declare sharedAct(): four in the workspace (indexed up
	// front) and a fifth outside workspace folders reached via a mapping (lazily
	// indexed only when Loader.cfc is scanned).
	for i := range 4 {
		p := filepath.Join(dir, "Comp"+string(rune('A'+i))+".cfc")
		if err := os.WriteFile(p, []byte(`component { function sharedAct() {} }`), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	extraPath := filepath.Join(extDir, "Extra.cfc")
	if err := os.WriteFile(extraPath, []byte(`component { function sharedAct() {} }`), 0o600); err != nil {
		t.Fatal(err)
	}

	// Caller.cfc calls sharedAct() on an untyped variable. Settled before
	// Loader.cfc runs (4 declarers), it would be reported; settled after
	// Loader.cfc lazily indexes Extra.cfc (5 declarers), sharedMember accepts it.
	caller := filepath.Join(dir, "Caller.cfc")
	loader := filepath.Join(dir, "Loader.cfc")

	if err := os.WriteFile(caller, []byte("component {\n\tfunction go() {\n\t\tx.sharedAct();\n\t}\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(loader, []byte("component {\n\tfunction load() {\n\t\tvar e = new ext.Extra();\n\t\te.sharedAct();\n\t}\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	wsFiles := []string{
		caller,
		loader,
		filepath.Join(dir, "CompA.cfc"),
		filepath.Join(dir, "CompB.cfc"),
		filepath.Join(dir, "CompC.cfc"),
		filepath.Join(dir, "CompD.cfc"),
	}
	opt := &Options{
		InferArgs:        true,
		WorkspaceFolders: []string{dir},
		Mappings:         map[string]string{"ext": extDir},
	}

	// Verify both file orders (caller first, loader first) produce 0 findings
	// even when files execute strictly sequentially (caller before loader).
	prev := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(prev)

	for _, order := range [][]string{{caller, loader}, {loader, caller}} {
		r := NewResolver(vfs.OS{}, wsFiles, opt)
		runner := lint.NewNativeRunner(lint.DefaultRegistry, "", "test")
		runner.SetAudit([]string{lint.UnresolvedCode}, false)
		runner.SetUnresolvedChecker(LintChecker(func() (*resolve.Resolver, *Options) { return r, opt }))

		run, err := runner.Lint(context.Background(), order)
		if err != nil {
			t.Fatal(err)
		}

		if len(run.Issues) != 0 {
			t.Errorf("order %v: got %d issues (%+v), want 0 once Extra.cfc is indexed", order, len(run.Issues), run.Issues)
		}
	}
}
