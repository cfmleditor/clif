package resolve

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/vfs"
)

// A chained call's argument can hold a createObject of its own. Typing the
// chain's hops matched the javaStubsPath rule anywhere in the hop's text, so
// the variable below was typed by the createObject inside setPriority's
// argument (the priority) instead of by what setPriority returns (the builder),
// and every builder method called on it was reported missing.
func TestChainHopIsNotTypedByACreateObjectInItsArguments(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	write := func(rel, body string) {
		t.Helper()

		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write("stubs/x/Cfg.cfc", `<cfcomponent><cffunction name="builder" returntype="stubs.x.Cfg$Builder"></cffunction></cfcomponent>`)
	write("stubs/x/Cfg$Builder.cfc", `<cfcomponent><cffunction name="setPriority" returntype="stubs.x.Cfg$Builder"><cfargument name="a"></cffunction><cffunction name="build"></cffunction></cfcomponent>`)
	write("stubs/x/Cfg$Priority.cfc", `<cfcomponent><cffunction name="valueOf" returntype="stubs.x.Cfg$Priority"><cfargument name="a"></cffunction></cfcomponent>`)

	tagSrc := "<cfcomponent>\n<cffunction name=\"send\">\n" +
		"\t<cfset var b = CreateObject(\"java\",\"x.Cfg\").builder()\n" +
		"\t\t.setPriority(\n\t\t\tCreateObject(\"java\",\"x.Cfg$Priority\").valueOf(\"HIGH\")\n\t\t)>\n" +
		"</cffunction>\n</cfcomponent>\n"
	scriptSrc := "component {\n\tfunction send() {\n" +
		"\t\tvar b = createObject(\"java\", \"x.Cfg\").builder().setPriority(createObject(\"java\", \"x.Cfg$Priority\").valueOf(\"HIGH\"));\n" +
		"\t}\n}\n"

	s := SettingsFromConfig(config.ResolveFile(&config.JSON{JavaStubsPath: "stubs"}, filepath.Join(dir, ".clif.json")), []string{dir})
	r := NewBatchResolver(vfs.OS{}, index.New(), &s)

	for name, src := range map[string]string{"tag": tagSrc, "script": scriptSrc} {
		path := filepath.Join(dir, name+".cfc")
		pr := r.ParseFile(path, src, BatchSpec())
		fs := pr.FuncScopeAt(3)

		var got string

		for _, ref := range pr.FuncComponentRefs(fs.Start, fs.End) {
			if ref.Variable == "b" {
				got = ref.Component
			}
		}

		if got != "stubs.x.Cfg$Builder" {
			t.Errorf("%s: b typed as %q, want stubs.x.Cfg$Builder (what setPriority returns)", name, got)
		}
	}
}
