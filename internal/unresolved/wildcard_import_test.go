package unresolved

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

func TestWildcardConstructor(t *testing.T) {
	dir := t.TempDir()
	page := filepath.Join(dir, "Spec.cfc")
	files := []string{page}

	for name, method := range map[string]string{"Widget.cfc": "nearby", "pkg/api/Widget.cfc": "start", "other/Widget.cfc": "stop"} {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(p, []byte("component {function "+method+"(){}}"), 0o600); err != nil {
			t.Fatal(err)
		}

		files = append(files, p)
	}

	for _, tc := range []struct{ imports, method, want string }{
		{"import pkg.api.*;", "start", ""},
		{"import pkg.api.*;", "nearby", "pkg.api.Widget"},
		{"import missing.*;", "nearby", ""},
		{"import other.Widget; import pkg.api.*;", "stop", ""},
		{"import pkg.api.*; import other.*;", "start", "ambiguous"},
		{"import other.*; import pkg.api.*;", "nearby", "ambiguous"},
		{"import pkg.api.*; import pkg.api.*;", "start", ""},
	} {
		t.Run(tc.imports+tc.method, func(t *testing.T) {
			src := tc.imports + "\ncomponent {function run(){var x=new Widget();x." + tc.method + "();}}"
			if err := os.WriteFile(page, []byte(src), 0o600); err != nil {
				t.Fatal(err)
			}

			rep := Scan(vfs.OS{}, files, []string{page}, &Options{Confidence: true, WorkspaceFolders: []string{dir}})
			if rep.Err != nil || (len(rep.Calls) > 0 && rep.Calls[0].Inference != nil) {
				t.Fatalf("%+v", rep)
			}

			if tc.want == "" && len(rep.Calls) == 0 {
				return
			}

			if tc.want == "" || len(rep.Calls) != 1 || !strings.Contains(rep.Calls[0].Reason, tc.want) {
				t.Fatalf("%+v", rep.Calls)
			}

			if tc.want == "ambiguous" {
				c := rep.Calls[0]
				if c.Category != CategoryObject || c.CandidateCount != 2 || len(c.Candidates) != 2 || c.Candidates[0].File != filepath.Join(dir, "other", "Widget.cfc") || c.Candidates[1].File != filepath.Join(dir, "pkg", "api", "Widget.cfc") {
					t.Fatalf("wrong candidates: %+v", c)
				}

				for _, name := range []string{"pkg.api.Widget", "other.Widget"} {
					if !strings.Contains(rep.Calls[0].Reason, name) {
						t.Errorf("missing %s", name)
					}
				}
			}
		})
	}
}
