package resolve

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/vfs"
)

// TestACallerIsParsedOnceUnderItsOwnConfig: a batch scan of several configs
// shares one caller index, so every config's resolver reads every config's
// callers, and each parsed them into a cache of its own: ContentBox's ten
// application configs parsed 478 caller files 1,441 times, and the scan took
// 68% longer. Parsed under the config that governs it (callerHome), a caller
// is parsed once, for every resolver that asks.
func TestACallerIsParsedOnceUnderItsOwnConfig(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"a/Application.cfc": `component { this.name = "a"; }`,
		"b/Application.cfc": `component { this.name = "b"; }`,
		"b/Caller.cfc":      `component { function run() { new a.Svc().go( new b.Thing() ); } }`,
	})

	idx := index.New()
	a := &Resolver{FS: vfs.OS{}, Index: idx, WorkspaceFolders: []string{dir}}
	b := &Resolver{FS: vfs.OS{}, Index: idx, WorkspaceFolders: []string{dir}}

	ShareCallerHomes([]*Resolver{a, b}, func(path string) *Resolver {
		if strings.Contains(filepath.ToSlash(path), "/b/") {
			return b
		}

		return a
	})

	caller := filepath.Join(dir, "b", "Caller.cfc")
	before := handlerParses.Load()

	fromA := a.callerParse(caller)
	fromB := b.callerParse(caller)

	if fromA == nil || fromA != fromB {
		t.Errorf("the two configs got different parses of one caller (%p, %p)", fromA, fromB)
	}

	if n := handlerParses.Load() - before; n != 1 {
		t.Errorf("the caller was parsed %d times, want once", n)
	}
}
