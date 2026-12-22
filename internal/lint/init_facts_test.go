package lint

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/vfs"
)

// TestInitFactsAreReadOncePerContent: a base component is analysed once for
// all the components extending it, and again when its text changes.
func TestInitFactsAreReadOncePerContent(t *testing.T) {
	base := filepath.Join(t.TempDir(), "Base.cfc")
	res := &resolve.Resolver{FS: vfs.OS{}}
	reads := 0

	ask := func(content string) initFacts {
		t.Helper()

		if err := os.WriteFile(base, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		facts, ok := initFactsOf(res, "ancestor", base, func(fc *FileContext) map[string]bool {
			reads++

			return collectComponentInitVars(fc)
		})
		if !ok {
			t.Fatal("the file was not read")
		}

		return facts
	}

	first := `component extends="Root" { include "mixin.cfm"; function init(){ variables.Cache = {}; } }`

	for range 3 {
		got := ask(first)
		if len(got.names) != 1 || got.names[0] != "cache" || got.extends != "Root" || len(got.includes) != 1 || got.includes[0] != "mixin.cfm" {
			t.Fatalf("got %+v", got)
		}
	}

	if reads != 1 {
		t.Errorf("analysed %d times for one text, want 1", reads)
	}

	if got := ask(`component { function init(){ variables.other = {}; } }`); len(got.names) != 1 || got.names[0] != "other" || got.extends != "" || reads != 2 {
		t.Errorf("after an edit: %+v, analysed %d times", got, reads)
	}
}
