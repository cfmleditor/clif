package lint

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// linting.includes replaces each .cflintrc's list; ShadowedIncludes names each
// .cflintrc whose list differs, once, with what clif adds and drops there.
func TestShadowedIncludes(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	write := func(rel, body string) string {
		t.Helper()

		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}

		return p
	}

	full := `{"inheritParent": false, "includes": [{"code": "MISSING_VAR"}, {"code": "OUTPUT_ATTR"}]}`
	write(".cflintrc", full)
	narrow := write("narrow/.cflintrc", `{"inheritParent": false, "includes": [{"code": "MISSING_VAR"}, {"code": "SQL_SELECT_STAR"}]}`)
	write("same/.cflintrc", full)

	files := []string{
		write("a.cfc", ""),
		write("inherits/b.cfc", ""), // no .cflintrc of its own: the root's applies
		write("narrow/c.cfc", ""),
		write("narrow/d.cfc", ""), // same .cflintrc: reported once
		write("same/e.cfc", ""),
	}

	got := ShadowedIncludes(files, []string{"missing_var", "OUTPUT_ATTR"})
	if len(got) != 1 {
		t.Fatalf("got %d shadows (%+v), want 1 (narrow/.cflintrc)", len(got), got)
	}

	if got[0].CFLintRC != narrow || !slices.Equal(got[0].Added, []string{"OUTPUT_ATTR"}) || !slices.Equal(got[0].Dropped, []string{"SQL_SELECT_STAR"}) {
		t.Errorf("got %+v", got[0])
	}

	if ShadowedIncludes(files, nil) != nil {
		t.Error("with no linting.includes nothing is replaced, so nothing should be reported")
	}
}
