package unresolved

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

func TestQueryLabelsEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, kind, engine, body string
		want                     bool
	}{
		{"typed", "query", "", "q.getMeta().getColumnLabels()", true},
		{"adobe", "query", "adobe", "q.getMeta().getColumnLabels()", true},
		{"lucee", "query", "lucee", "q.getMeta().getColumnLabels()", false},
		{"untyped", "any", "", "q.getMeta().getColumnLabels()", false},
		{"other", "query", "", "q.other().getColumnLabels()", false},
		{"arguments", "query", "", "q.getMeta(1).getColumnLabels()", false},
		{"rebound", "query", "", "local.q = other; q.getMeta().getColumnLabels()", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "Demo.cfc")

			src := "component {\nfunction show(" + tc.kind + " q){\n" + tc.body + ";\n}\n}"
			if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
				t.Fatal(err)
			}

			files := []string{file}
			rep := Scan(vfs.OS{}, files, files, &Options{NativeEngine: tc.engine, Confidence: true})
			found := false

			for i := range rep.Calls {
				if inf := rep.Calls[i].Inference; inf != nil && inf.Policy == "adobe-query-metadata" {
					found = true
				}
			}

			if rep.Err != nil || found != tc.want {
				t.Fatalf("found %t want %t %+v", found, tc.want, rep.Calls)
			}
		})
	}
}
