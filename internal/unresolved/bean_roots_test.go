package unresolved

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/vfs"
)

func TestFactoryScanRoots(t *testing.T) {
	for _, tc := range []struct {
		name, roots string
		want        bool
	}{
		{"single", "/models", true},
		{"conflict", "/models,/other", false},
		{"absent", "/unrelated", false},
		{"dynamic", "/#models#", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			page := filepath.Join(dir, "Demo.cfc")

			var files []string

			for name, src := range map[string]string{
				"Demo.cfc": `component {function test(){
 variables.factory=new framework.ioc("` + tc.roots + `");
 var user=variables.factory.getBean("User");
 user.checkName();
 }}`,
				"User.cfc":              "component{}",
				"models/beans/User.cfc": "component{function checkName(){}}",
				"other/User.cfc":        "component{function checkName(){}}",
			} {
				p := filepath.Join(dir, name)
				if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
					t.Fatal(err)
				}

				if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
					t.Fatal(err)
				}

				files = append(files, p)
			}

			opt := &Options{Confidence: true, WorkspaceFolders: []string{dir}, Resolvers: []parser.Resolver{{Match: `getBean("$1")`, Resolve: "$1", Prefix: "getBean"}}}
			rep := Scan(vfs.OS{}, files, []string{page}, opt)
			found := false

			for i := range rep.Calls {
				if inf := rep.Calls[i].Inference; inf != nil && inf.Policy == "fw1-bean-root" {
					found = true
				}
			}

			if rep.Err != nil || found != tc.want {
				t.Fatalf("%v", rep.Calls)
			}
		})
	}
}
