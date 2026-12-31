package server

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/path"
)

// What a string can name, a method or a Java class, and what `import` can, is
// what completes there; and no method in a string that is text. "|" is the
// cursor.
func TestCompletionOfWhatAStringNames(t *testing.T) {
	const svc = "<cfset svc = new Svc()>"

	for _, c := range []struct {
		code string
		want string // a label, "" for none of the methods or classes
	}{
		{`<cfinvoke component="Svc" method="|">`, "save"},
		{`<cfinvoke component="Svc" method="sa|" id="1">`, "save"},
		{svc + `<cfinvoke component="#svc#" method="|">`, "save"},
		{`<cffunction name="mine"></cffunction><cfinvoke method="|">`, "mine"},
		{svc + `<cfset invoke( svc, "|" )>`, "save"},
		{`<cfscript>svc = new Svc(); invoke( svc, "sa|" );</cfscript>`, "save"},
		{`<cfscript>invoke( "Svc", "|", { id: 1 } );</cfscript>`, "save"},
		{`<cfscript>svc = new Svc(); svc[ "|" ]();</cfscript>`, "save"},
		{`<cfscript>svc = new Svc(); svc[ "|" ] = 1;</cfscript>`, ""},
		{`<cfscript>svc = new Svc(); invoke( svc, "save", { a: "|" } );</cfscript>`, ""},
		{svc + `<cfinvoke component="#svc#" method="save" returnvariable="|">`, ""},
		{`<cfset x = createObject( "java", "java.util.Hash|" )>`, "java.util.HashMap"},
		{`<cfobject type="java" class="HashM|" name="x">`, "java.util.HashMap"},
		{`<cfset x = createObject( "com", "java.util.|" )>`, ""},
		{`<cfset x = createObject( "component", "java.util.|" )>`, ""},
		{"<cfscript>\nimport Sv|;\n</cfscript>", "Svc"},
		{"<cfscript>import Sv|</cfscript>", "Svc"},
		{"<cfscript>x.import Sv|</cfscript>", ""},
		{`<cfscript>svc = new Svc(); svc.|;</cfscript>`, "save"},
		{`<cfscript>svc = new Svc(); log( "svc.|" );</cfscript>`, ""},
		{`<cfscript>svc = new Svc(); log( "#svc.|#" );</cfscript>`, "save"},
		{`<cfscript>svc = new Svc(); evaluate( "svc.|" );</cfscript>`, "save"},
	} {
		dir := t.TempDir()
		s := newTestServer()

		text := "component {\n\tfunction save( required id ) {}\n\tprivate function hidden() {}\n}"

		file := filepath.Join(dir, "Svc.cfc")
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}

		openDoc(t, s, path.ToURI(file), text)

		at := strings.IndexByte(c.code, '|')
		src := c.code[:at] + c.code[at+1:]
		docURI := path.ToURI(filepath.Join(dir, "a.cfm"))
		openDoc(t, s, docURI, src)

		labels := labelsAt(t, s, string(docURI), strings.Count(src[:at], "\n"), at-strings.LastIndexByte(src[:at], '\n')-1)

		for _, label := range []string{"save", "hidden", "mine", "java.util.HashMap", "Svc"} {
			if got := slices.Contains(labels, label); got != (label == c.want) {
				t.Errorf("%q: %s offered: %v, among %d", c.code, label, got, len(labels))
			}
		}
	}
}
