package refs

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

// A search parses only the files whose text may hold a call of the name, and
// leaves out none that does.
func TestMayUse(t *testing.T) {
	for src, want := range map[string]bool{
		"save()":                          true,
		"x = o.SAVE ( 1 )":                true,
		"o.save\n\t()":                    true,
		"o.save /* it */ ( 1 )":           true,
		"<cfset o.save <!--- it ---> ()>": true,
		"o[\"save\"]()":                   true,
		"invoke( o, 'save' )":             true,
		"<cfinvoke component=\"a\" method=\"save\">":                    true,
		"<cfinvoke component=\"a\" method = save returnvariable=\"r\">": true,
		"// a function\nsave();":                                        true,
		"function save() {} save();":                                    true,
		"autosave() + save2() + $save() + save();":                      true,
		"function save() {}":                                            false,
		"public any function\tsave( required a ) {}":                    false,
		"<cffunction access=\"public\" name = \"save\">":                false,
		"autosave(); saved(); resave = 1;":                              false,
		"save = 1; // save the page":                                    false,
		"x = o.save;":                                                   true,
		"map( a, save )":                                                true,
		"return save;":                                                  true,
		"var save; save++":                                              false,
		"":                                                              false,
	} {
		if call, other := mayUse(src, "save"); (call || other) != want {
			t.Errorf("mayUse(%q) = %v %v, want %v", src, call, other, want)
		}
	}
}

// A method called by its name in a string or an attribute is used, by the page
// or the function that does.
func TestFindReadsCallsByName(t *testing.T) {
	dir := t.TempDir()
	for name, src := range map[string]string{
		"A.cfc": "component {\n\tfunction save() {}\n\tfunction other() { return invoke( \"\", \"save\" ); } }",
		"B.cfc": "component { function save() {} }",
		"page.cfm": `<cfset a = new A()><cfset b = new B()>
<cfinvoke component="A" method=save returnvariable="r">
<cfinvoke component="#a#" method="save">
<cfset x = invoke( a, "save", { b = [ 1, 2 ] } )>
<cfinvoke component="B" method="save">
<cfset invoke( b, 'save' )>
<!--- <cfinvoke component="A" method="save"> --->
<cfinvoke component="A" method="get#x#">
<cfinvoke component="A" method="saveAll">
<cfset o.invoke( a, "save" )>
<cfset invoke( a, "load", [ "save" ] )>
`,
		"Script.cfc": "component {\n\tfunction run() {\n\t\tvar a = new A();\n\t\tinvoke( a, \"save\" );\n\t}\n}\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	entries := Find(vfs.OS{}, []string{dir}, &Options{
		FuncName: "save", SourceFile: filepath.Join(dir, "A.cfc"), Resolver: testResolver(dir),
	})

	got := make([]string, 0, len(entries))
	for i := range entries {
		e := &entries[i]
		got = append(got, fmt.Sprintf("%s:%d %s %v %v", filepath.Base(e.File), e.Line+1, e.Function, e.Resolved, e.ByName))
	}

	want := []string{
		"A.cfc:3 other true true",
		"Script.cfc:4 run true true",
		"page.cfm:2  true true",
		"page.cfm:3  true true",
		"page.cfm:4  true true",
	}

	slices.Sort(got)

	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
