package unresolved

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

func TestControllerEvidence(t *testing.T) {
	for _, tc := range []struct{ body, target string }{
		{"controller.getRenderer().renderView();", "coldbox.system.web.Renderer"},
		{"controller.getRenderer().renderViewComposite();", ""},
		{"controller.getRenderer().renderViewTypo();", ""},
		{"controller.getRenderer(1).renderView();", ""},
		{"other.getRenderer().renderView();", ""},
		{"var controller=other;controller.getRenderer().renderView();", ""},
		{"controller.getWireBox().getInstance();", "coldbox.system.ioc.Injector"},
	} {
		t.Run(tc.body, func(t *testing.T) {
			dir := t.TempDir()

			root := filepath.Join(dir, "coldbox", "system")
			if err := os.MkdirAll(root, 0o750); err != nil {
				t.Fatal(err)
			}

			page := filepath.Join(root, "FrameworkSupertype.cfc")

			src := `component {property name="controller";function run(){` + tc.body + `}}`
			if err := os.WriteFile(page, []byte(src), 0o600); err != nil {
				t.Fatal(err)
			}

			files := []string{page}
			r := Scan(vfs.OS{}, files, files, &Options{Confidence: true, WorkspaceFolders: []string{dir}, keepUntypedHops: true})
			got := ""

			for i := range r.Calls {
				if inf := r.Calls[i].Inference; inf != nil && inf.Policy == "coldbox-service" {
					got = inf.Target
				}
			}

			if got != tc.target || len(r.Calls) == 0 {
				t.Fatalf("want %q got %q %+v", tc.target, got, r.Calls)
			}
		})
	}
}
