package unresolved

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

func TestHibernateDialectEvidence(t *testing.T) {
	for _, tc := range []struct {
		expr string
		want int
	}{
		{"ormGetSessionFactory().getDialect().toString()", 2},
		{"ormGetSessionFactory().GETDIALECT()", 1},
		{"ormGetSessionFactory().getDialect(42).toString()", 0},
		{"ormGetSessionFactory().getDialect().toString(1)", 1},
		{"ormGetSessionFactory().getDialect().typo()", 1},
		{"ormGetSessionFactory().getDialects()", 0},
		{"ormGetSession().getDialect()", 0},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "page.cfm")
			if err := os.WriteFile(file, []byte("<cfscript>writeOutput("+tc.expr+");</cfscript>"), 0o600); err != nil {
				t.Fatal(err)
			}

			files := []string{file}
			rep := Scan(vfs.OS{}, files, files, &Options{Confidence: true})
			got := 0

			for i := range rep.Calls {
				if inf := rep.Calls[i].Inference; inf != nil && inf.Policy == "hibernate-spi" {
					got++
				}
			}

			if rep.Err != nil || len(rep.Calls) == 0 || got != tc.want {
				t.Fatalf("got %d want %d %+v", got, tc.want, rep.Calls)
			}
		})
	}
}
