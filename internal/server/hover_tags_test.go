package server

import (
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

func TestHoverOnATagsAttributeAndAScriptTag(t *testing.T) {
	script := func(s string) string { return "component {\n function f() {\n  " + s + "\n }\n}" }

	for name, c := range map[string]struct{ src, want string }{
		"an attribute of a tag":                    {`<cfhttp ¦method="get" url="x">`, "attribute of `<cfhttp>`"},
		"the end of an attribute's name":           {`<cfhttp method¦="get" url="x">`, "attribute of `<cfhttp>`"},
		"an attribute named like a function":       {`<cfqueryparam ¦list="true">`, "attribute of `<cfqueryparam>`"},
		"a variable a tag sets":                    {`<cfset ¦method = 1>`, ""},
		"a word of an attribute's value":           {`<cfhttp url="http://x/?¦method=1">`, ""},
		"a tag in script":                          {script(`¦lock name="l" timeout=5 { x(); }`), "<cflock>"},
		"a tag in script with a block only":        {script(`¦transaction { x(); }`), "<cftransaction>"},
		"an attribute of a tag in script":          {script(`lock name="l" ¦timeout=5 { x(); }`), "attribute of `<cflock>`"},
		"an attribute on a line of its own":        {script("lock name=\"l\"\n    ¦timeout=5 { x(); }"), "attribute of `<cflock>`"},
		"an attribute after a struct":              {script(`lock name={ a: 1 } ¦timeout=5 { x(); }`), "attribute of `<cflock>`"},
		"an attribute of a tag called":             {script(`cfhttp( url="x", ¦method="get" );`), "attribute of `<cfhttp>`"},
		"an attribute of a component":              {"component ¦output=false { }", "attribute of `<cfcomponent>`"},
		"a variable named like a tag":              {script(`¦lock = 1;`), ""},
		"a statement after a tag's block":          {script("lock name=\"l\" { x(); }\n  ¦timeout = 5;"), ""},
		"a statement in a tag's block":             {script("lock name=\"l\" {\n   ¦timeout = 5;\n  }"), ""},
		"a named argument of another function":     {script(`send( ¦method="get" );`), ""},
		"a struct's key":                           {script(`var a = { ¦lock: { b: 1 } };`), ""},
		"a member assigned after a tag's block":    {script("lock name=\"l\" { x(); }\n  this.¦timeout = 5;"), ""},
		"a member assigned after a tag":            {script("param name=\"l\"\n  this.¦default = 5;"), ""},
		"an argument of a method named like a tag": {script(`x.cfhttp( ¦method="get" );`), ""},
	} {
		t.Run(name, func(t *testing.T) {
			got, _, _ := callFeatures(t, nil, c.src)
			got = strings.NewReplacer(`\u003c`, "<", `\u003e`, ">").Replace(got)

			if c.want == "" && got != "null" || !strings.Contains(got, c.want) {
				t.Errorf("hover = %.200s, want %q", got, c.want)
			}
		})
	}
}

func TestAddVarInALoopHeaderAndOnADollarName(t *testing.T) {
	for line, want := range map[string]string{
		"  for ( key in items ) {":     "  for ( var key in items ) {",
		"  for(i=1; i<=3; i++) {":      "  for(var i=1; i<=3; i++) {",
		"  $ = getBean( 'x' );":        "  var $ = getBean( 'x' );",
		"  <cfset $ = getBean( 'x' )>": "  <cfset var $ = getBean( 'x' )>",
		"  for ( var key in items ) {": "",
		"  for ( key.x in items ) {":   "",
		"  for ( ; i < 3; i++ ) {":     "",
		"  forms = 1;":                 "  var forms = 1;",
		"  params.data = 1;":           "",
	} {
		s := newTestServer()
		docURI := uri.File("/workspace/v.cfc")
		openDoc(t, s, docURI, line)

		got := ""

		diag := protocol.Diagnostic{Code: protocol.String("MISSING_VAR"), Message: protocol.String("")}
		for _, a := range quickFixesFor(t, s, docURI, []protocol.Diagnostic{diag}) {
			if strings.HasPrefix(a.Title, "Add") {
				got = applyActionEdit(t, line, &a)
			}
		}

		if got != want {
			t.Errorf("%q: fixed to %q, want %q", line, got, want)
		}
	}
}

// A word that ends the text, or is cut off by it, is read without a panic.
func TestScriptTagAtTheEndOfAFile(_ *testing.T) {
	src := `component { function f() { lock name="l" timeout=5 { cfhttp( url={ a: 1 }, method="x" ); } } }`
	for end := range len(src) + 1 {
		for at := range end + 1 {
			parser.ScriptTagAt(src[:end], at)
			parser.TagAttrAt(src[:end], at)
		}
	}
}
