package resolve

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/vfs"
)

// A template path finds its file whatever case it is in, the exact name first.
func TestTemplatePathLetsTheCaseGo(t *testing.T) {
	dir := t.TempDir()

	for _, f := range []string{"Views/Header.cfm", "app/page.cfm", "app/Sub/x.cfm"} {
		p := filepath.Join(dir, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	r := &Resolver{FS: vfs.OS{}, Index: index.New(), WorkspaceFolders: []string{dir}}

	for raw, want := range map[string]string{
		"page.cfm":            "app/page.cfm",
		"PAGE.CFM":            "app/page.cfm",
		"sub/X.cfm":           "app/Sub/x.cfm",
		"../views/header.cfm": "Views/Header.cfm",
		"/views/HEADER.cfm":   "Views/Header.cfm",
		"sub":                 "",
		"none/x.cfm":          "",
		"/none.cfm":           "",
	} {
		got := r.TemplatePath(raw, filepath.Join(dir, "app"))
		if want != "" {
			want = filepath.Join(dir, filepath.FromSlash(want))
		}

		// A file system that ignores case answers with the path as asked.
		if !strings.EqualFold(got, want) {
			t.Errorf("%s: got %q, want %q", raw, got, want)
		}
	}
}
