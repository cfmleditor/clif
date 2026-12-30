package unresolved

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

func TestIndexedLocalChain(t *testing.T) {
	const (
		fill  = "items[key]=new Item();"
		chain = "items[key].next().ready();"
	)
	for _, tc := range []struct {
		name, body string
		want       bool
	}{
		// Every value the struct holds is known: the call is followed, and no
		// inference is asked for (TestALocalCollectionHoldsWhatIsPutInIt).
		{"typed", fill + chain, false},
		{"handed over", fill + "keep(items);" + chain, true},
		{"tag cache", `<cfcomponent>
 <cffunction name="run">
 <cfset var items=structNew()>
 <cfif reuse>
 <cfset items[key]=variables.cache[key]>
 <cfelse>
 <cfset items[key]=new Item()>
 </cfif>
 <cfset variables.cache=items>
 <cfset items[key].next().ready()>
 </cffunction>
 </cfcomponent>`, true},
		{"factory", "var store=new Store();items[key]=store.read();keep(items);" + chain, true},
		{"wrong scope", "items[key].next().ready();", false},
		{"private hop", fill + "items[key].secret().ready();", false},
		{"wrong method", fill + "items[key].next().typo();", false},
		{"private", fill + "items[key].next().hidden();", false},
		{"other value", fill + "items[other]=new Other();" + chain, false},
		{"unknown", fill + "items[other]=input;" + chain, false},
		{"later", chain + fill, false},
		{"missing result", fill + "items[key].unknown().ready();", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()

			demo := "component {function run(input){\nvar items=structNew();\n" + tc.body + "\n}\n function other(){var items=structNew();items[key]=new Item();} }"
			if tc.body[0] == '<' {
				demo = tc.body
			}

			var files []string

			for name, src := range map[string]string{
				"Item.cfc":   `component { Result function next(){return new Result();} private Result function secret(){return new Result();} }`,
				"Store.cfc":  `component { Item function read(){return new Item();} }`,
				"Result.cfc": `component { function ready(){} private function hidden(){} }`,
				"Other.cfc":  `component { function next(){} }`,
				"Demo.cfc":   demo,
			} {
				p := filepath.Join(dir, name)
				if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
					t.Fatal(err)
				}

				files = append(files, p)
			}

			rep := Scan(vfs.OS{}, files, []string{filepath.Join(dir, "Demo.cfc")}, &Options{Confidence: true, WorkspaceFolders: []string{dir}})
			found := false

			if tc.name == "typed" && len(rep.Calls) > 0 {
				t.Fatalf("%+v, want nothing to report", rep.Calls)
			}

			for i := range rep.Calls {
				c := &rep.Calls[i]
				if inf := c.Inference; inf != nil && inf.Policy == "indexed-local" {
					if inf.Target != filepath.Join(dir, "Result.cfc") || c.Function != "ready" {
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
