package path

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRound5_MatchesGlobEdgeCases(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		path string
		glob string
		want bool
	}{
		// Suffix after ** must match only the relative tail after base, not base segments.
		{"double-star suffix must not match base segment", "/ws/models/User.cfc", "/ws/models/**/models/*.cfc", false},
		{"double-star suffix matches nested segment", "/ws/models/models/User.cfc", "/ws/models/**/models/*.cfc", true},
		{"double-star suffix matches deeper nested segment", "/ws/models/a/models/User.cfc", "/ws/models/**/models/*.cfc", true},

		// Leading and root ** globs.
		{"leading double-star relative", "a/b/User.cfc", "**/*.cfc", true},
		{"leading double-star dot-slash", "./a/b/User.cfc", "./**/*.cfc", true},
		{"root double-star absolute", "/ws/a/b/User.cfc", "/**/*.cfc", true},
		{"root double-star rejects relative", "ws/a/b/User.cfc", "/**/*.cfc", false},

		// Trailing slash directory globs.
		{"trailing slash dir prefix", "vendor/foo/Bar.cfc", "vendor/", true},
		{"trailing slash abs dir prefix", "/ws/vendor/Bar.cfc", "/ws/vendor/", true},
		{"empty glob does not match", "/ws/foo.cfc", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := MatchesGlob(tc.path, []string{tc.glob}); got != tc.want {
				t.Errorf("MatchesGlob(%q, [%q]) = %v, want %v", tc.path, tc.glob, got, tc.want)
			}
		})
	}
}

func TestRound5_ExpandGlobRelativeSuffix(t *testing.T) {
	dir := t.TempDir()
	modelsDir := filepath.Join(dir, "models")
	nestedModels := filepath.Join(modelsDir, "models")

	if err := os.MkdirAll(nestedModels, 0o750); err != nil {
		t.Fatal(err)
	}

	topFile := filepath.Join(modelsDir, "Top.cfc")
	nestedFile := filepath.Join(nestedModels, "Nested.cfc")

	for _, f := range []string{topFile, nestedFile} {
		if err := os.WriteFile(f, []byte("component {}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	got := ExpandGlob(filepath.Join(modelsDir, "**", "models", "*.cfc"))
	if len(got) != 1 || got[0] != nestedFile {
		t.Fatalf("ExpandGlob matched %v, want [%s]", got, nestedFile)
	}
}

func TestRound5_MergeMappingsFoldCaseInsensitive(t *testing.T) {
	t.Parallel()

	dst := map[string]string{"myPlugin": "/assumed/path"}
	mergeMappingsFold(dst, map[string]string{"MYPLUGIN": "/explicit/path"})

	if len(dst) != 1 {
		t.Fatalf("expected 1 mapping after case-insensitive merge, got %v", dst)
	}

	if got, ok := lookupFold(dst, "myplugin"); !ok || got != "/explicit/path" {
		t.Fatalf("lookupFold(myplugin) = (%q, %v), want (/explicit/path, true)", got, ok)
	}
}
