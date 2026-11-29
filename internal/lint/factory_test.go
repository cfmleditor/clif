package lint

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestNewEngineRefusesAnUnknownName: a misspelt engine is an error, never a
// quiet fall-through to the CFLint subprocess.
func TestNewEngineRefusesAnUnknownName(t *testing.T) {
	if _, err := NewEngine(context.Background(), "natve", "", "test"); err == nil {
		t.Error(`NewEngine("natve") succeeded, want an error`)
	}

	for _, name := range []string{"", "native", " Native "} {
		e, err := NewEngine(context.Background(), name, "", "test")
		if _, ok := e.(*NativeRunner); err != nil || !ok {
			t.Errorf("NewEngine(%q) = %T, %v, want the native runner", name, e, err)
		}
	}
}

// TestHybridWithoutCFLintDoesNotPanic: when CFLint cannot be had, hybrid's
// fallback is a nil interface, not a typed nil runner that passes the nil
// check and panics on first use.
func TestHybridWithoutCFLintDoesNotPanic(t *testing.T) {
	t.Setenv("CLIF_CFLINT", filepath.Join(t.TempDir(), "missing"))

	e, err := NewEngine(context.Background(), "hybrid", "", "test")
	if err != nil {
		t.Fatal(err)
	}

	h, ok := e.(*HybridRunner)
	if !ok {
		t.Fatalf("NewEngine(hybrid) = %T, want *HybridRunner", e)
	}

	if h.fallback != nil {
		t.Fatalf("fallback = %#v, want nil when CFLint is unavailable", h.fallback)
	}

	file := filepath.Join(t.TempDir(), "page.cfm")
	if err := os.WriteFile(file, []byte("<cfset x = 1 />\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := e.Lint(context.Background(), []string{file}); err != nil {
		t.Fatal(err)
	}
}
