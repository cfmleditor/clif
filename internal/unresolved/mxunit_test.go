package unresolved

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

func TestMXUnitFactoryEvidence(t *testing.T) {
	const (
		runner  = "mxunit.framework.TestSuiteRunner"
		factory = "createTestCaseFromComponentOrComponentName"
		call    = factory + "(suite.ComponentObject)"
	)
	for _, tc := range []struct {
		name, base, expr, extra, override string
		want                              bool
	}{
		{"inherited", runner, call, "", "", true},
		{"unrelated", "other.TestSuiteRunner", call, "", "", false},
		{"overridden", runner, call, "", "function " + factory + "(obj){}", false},
		{"rebound", runner, call, "local.subject=other;", "", false},
		{"shadowed", runner, call, "local." + factory + "=other;", "", false},
		{"another hop", runner, call + ".getOther()", "", "", false},
		{"extra argument", runner, factory + "(obj,other)", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := filepath.Join(t.TempDir(), "Runner.cfc")

			src := `component extends="` + tc.base + `" {
 ` + tc.override + `
 function run(suite){
 local.subject=` + tc.expr + `;
 ` + tc.extra + `
 subject.okToRunBeforeTests();
 subject.initProperties();
 subject.typo();
 }
 }`
			if err := os.WriteFile(page, []byte(src), 0o600); err != nil {
				t.Fatal(err)
			}

			files := []string{page}
			rep := Scan(vfs.OS{}, files, files, &Options{Confidence: true})
			found := false

			for i := range rep.Calls {
				c := &rep.Calls[i]
				if inf := c.Inference; inf != nil && inf.Policy == "mxunit-test-case" {
					if c.Function != "okToRunBeforeTests" || inf.Target != "mxunit.framework.TestCase" || inf.Level != ConfidenceMedium {
						t.Fatal(c, inf)
					}

					found = true
				}
			}

			if rep.Err != nil || found != tc.want {
				t.Fatalf("%v %+v", rep.Err, rep.Calls)
			}
		})
	}
}
