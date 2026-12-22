package unresolved

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/vfs"
)

// panicReadFS panics reading one file, as a bad file might on its way
// through a scan.
type panicReadFS struct {
	vfs.FS
	bad string
}

func (p panicReadFS) ReadFile(path string) ([]byte, error) {
	if filepath.Base(path) == p.bad {
		panic("a bad file")
	}

	return p.FS.ReadFile(path)
}

func (p panicReadFS) ReadFileString(path string) (string, error) {
	data, err := p.ReadFile(path)

	return string(data), err
}

// A panic on one file ends neither the scan nor the process it runs in (the
// editor's export runs a scan inside the language server), and the file is
// reported as one the scan could not check rather than left out.
func TestAScanSurvivesAPanicOnOneFile(t *testing.T) {
	dir := t.TempDir()
	good, bad := filepath.Join(dir, "good.cfm"), filepath.Join(dir, "bad.cfm")

	for _, f := range []string{good, bad} {
		if err := os.WriteFile(f, []byte(`<cfset x = 1>`), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	rep := Scan(panicReadFS{FS: vfs.OS{}, bad: "bad.cfm"}, []string{good, bad}, nil, &Options{})

	var failed []Call

	for _, c := range rep.Calls {
		if strings.HasPrefix(c.Reason, ScanFailedReason) {
			failed = append(failed, c)
		}
	}

	if len(failed) != 1 || failed[0].File != bad {
		t.Fatalf("entries for a failed scan = %v, want one for bad.cfm", failed)
	}
}

// A panic while PrepareDI inspects an Application.cfc on its worker goroutine
// must not crash the scan or the language server.
func TestAScanSurvivesAPanicDuringPrepareDI(t *testing.T) {
	dir := t.TempDir()
	app := filepath.Join(dir, "Application.cfc")
	good := filepath.Join(dir, "good.cfm")

	if err := os.WriteFile(app, []byte(`component { this.name = "app"; }`), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(good, []byte(`<cfset x = 1>`), 0o600); err != nil {
		t.Fatal(err)
	}

	panicked := false
	fsys := &countingPanicFS{FS: vfs.OS{}, bad: "Application.cfc", onPanic: func() { panicked = true }}
	child := resolve.NewBatchResolver(fsys, index.New(), &resolve.Settings{WorkspaceFolders: []string{dir}})

	rep := Scan(vfs.OS{}, []string{good}, []string{dir}, &Options{
		ResolverFor: func(base *resolve.Resolver, _ string) *resolve.Resolver {
			child.Index = base.Index

			return child
		},
	})

	if !panicked {
		t.Fatal("PrepareDI did not read the panicking Application.cfc")
	}

	if len(rep.Calls) != 0 {
		t.Fatalf("unexpected unresolved calls after PrepareDI panic: %v", rep.Calls)
	}
}

type countingPanicFS struct {
	vfs.FS
	bad     string
	onPanic func()
}

func (p *countingPanicFS) ReadFile(path string) ([]byte, error) {
	if filepath.Base(path) == p.bad {
		if p.onPanic != nil {
			p.onPanic()
		}

		panic("bad Application.cfc during DI discovery")
	}

	return p.FS.ReadFile(path)
}

func (p *countingPanicFS) ReadFileString(path string) (string, error) {
	data, err := p.ReadFile(path)

	return string(data), err
}
