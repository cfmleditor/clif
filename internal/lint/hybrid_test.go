package lint

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/lint/report"
	"go.lsp.dev/protocol"
)

// fakeFallback stands in for CFLint: it reports every finding it is given,
// for any file, as CFLint would with no .cflintrc limiting it.
type fakeFallback struct {
	ids []string
}

func (f *fakeFallback) run(files []string) *report.Run {
	run := &report.Run{}

	for _, file := range files {
		for _, id := range f.ids {
			run.Issues = append(run.Issues, report.RunIssue{
				ID:        id,
				Severity:  "WARNING",
				Locations: []report.Location{{File: file, Line: 1, Column: 1}},
			})
		}
	}

	return run
}

func (f *fakeFallback) Lint(_ context.Context, files []string) (*report.Run, error) {
	return f.run(files), nil
}

func (f *fakeFallback) LintContent(_ context.Context, sources []report.Source) (*report.Run, error) {
	files := make([]string, len(sources))
	for i := range sources {
		files[i] = sources[i].Path
	}

	return f.run(files), nil
}

func (f *fakeFallback) Scan(_ context.Context, _ string) ([]protocol.Diagnostic, error) {
	out := make([]protocol.Diagnostic, len(f.ids))
	for i, id := range f.ids {
		out[i] = protocol.Diagnostic{Code: protocol.String(id)}
	}

	return out, nil
}

func (f *fakeFallback) ScanFiles(ctx context.Context, files []string) (map[string][]protocol.Diagnostic, error) {
	run, err := f.Lint(ctx, files)
	if err != nil {
		return nil, err
	}

	return run.Diagnostics(), nil
}

// A .clif.json linting.includes allowlist must hold in hybrid mode too: CFLint
// reads only .cflintrc, so with none present it runs every rule, and those
// findings must not be merged in for rules the allowlist leaves out.
func TestHybridHonoursClifIncludes(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	file := filepath.Join(dir, "a.cfc")

	if err := os.WriteFile(file, []byte("component {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	native := NewNativeRunner(DefaultRegistry, "", "test")
	native.SetConfigOverrides(ConfigOverrides{Includes: []string{"SOME_FALLBACK_ONLY_RULE"}})

	h := NewHybridRunner(native, &fakeFallback{ids: []string{"SOME_FALLBACK_ONLY_RULE", "OTHER_FALLBACK_ONLY_RULE"}})

	run, err := h.Lint(context.Background(), []string{file})
	if err != nil {
		t.Fatal(err)
	}

	var got []string
	for _, iss := range run.Issues {
		got = append(got, iss.ID)
	}

	if len(got) != 1 || got[0] != "SOME_FALLBACK_ONLY_RULE" {
		t.Fatalf("Lint issues = %v, want only SOME_FALLBACK_ONLY_RULE", got)
	}

	diags, err := h.Scan(context.Background(), file)
	if err != nil {
		t.Fatal(err)
	}

	if len(diags) != 1 || diags[0].Code != protocol.String("SOME_FALLBACK_ONLY_RULE") {
		t.Fatalf("Scan diagnostics = %v, want only SOME_FALLBACK_ONLY_RULE", diags)
	}
}

// With every included rule implemented natively, CFLint must not run at all,
// whether the allowlist comes from .cflintrc or .clif.json.
func TestHybridSkipsFallbackWhenClifIncludesAreNative(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	file := filepath.Join(dir, "a.cfc")

	native := NewNativeRunner(DefaultRegistry, "", "test")
	native.SetConfigOverrides(ConfigOverrides{Includes: []string{"MISSING_VAR"}})

	h := NewHybridRunner(native, &fakeFallback{})
	if h.needsFallback([]string{file}) {
		t.Fatal("needsFallback = true with a .clif.json includes list of native rules only")
	}
}
