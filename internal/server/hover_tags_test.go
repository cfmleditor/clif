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
		"a variable a tag sets":                    {`<cfset ¦method = 1>`, "<cfset method = 1>"},
		"a word of an attribute's value":           {`<cfhttp url="http://x/?¦method=1">`, ""},
		"a tag in script":                          {script(`¦lock name="l" timeout=5 { x(); }`), "<cflock>"},
		"a tag in script with a block only":        {script(`¦transaction { x(); }`), "<cftransaction>"},
		"an attribute of a tag in script":          {script(`lock name="l" ¦timeout=5 { x(); }`), "attribute of `<cflock>`"},
		"an attribute on a line of its own":        {script("lock name=\"l\"\n    ¦timeout=5 { x(); }"), "attribute of `<cflock>`"},
		"an attribute after a struct":              {script(`lock name={ a: 1 } ¦timeout=5 { x(); }`), "attribute of `<cflock>`"},
		"an attribute of a tag called":             {script(`cfhttp( url="x", ¦method="get" );`), "attribute of `<cfhttp>`"},
		"an attribute of a component":              {"component ¦output=false { }", "attribute of `<cfcomponent>`"},
		"a variable named like a tag":              {script(`¦lock = 1;`), "\\nlock = 1\\n"},
		"a statement after a tag's block":          {script("lock name=\"l\" { x(); }\n  ¦timeout = 5;"), "\\ntimeout = 5\\n"},
		"a statement in a tag's block":             {script("lock name=\"l\" {\n   ¦timeout = 5;\n  }"), "\\ntimeout = 5\\n"},
		"a named argument of another function":     {script(`send( ¦method="get" );`), ""},
		"a struct's key":                           {script(`var a = { ¦lock: { b: 1 } };`), ""},
		"a member assigned after a tag's block":    {script("lock name=\"l\" { x(); }\n  this.¦timeout = 5;"), "this.timeout = 5"},
		"a member assigned after a tag":            {script("param name=\"l\"\n  this.¦default = 5;"), "this.default = 5"},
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
			parser.ScriptTagAttrAt(parser.ClassifyRegions(src[:end]), at)
		}
	}
}

func TestCompletionOffersAScriptTagsAttributes(t *testing.T) {
	in := func(s string) string { return "component {\n function f() {\n  " + s + "\n }\n}" }

	for name, c := range map[string]struct{ src, want, not string }{
		"after the tag":                 {in(`lock |`), `timeout="$1" scope="$1"`, ""},
		"a name being typed":            {in(`lock name="l" ti| { x(); }`), `timeout="$1"`, `name="$1"`},
		"a name that has its value":     {in(`lock name="l" ti|=5 { x(); }`), "timeout", `timeout="$1" name`},
		"a name valued with a colon":    {in(`cfhttp( ur|:"x" );`), "url", `url="$1"`},
		"one given further on":          {in(`lock | name="l" { x(); }`), `timeout="$1"`, `name="$1"`},
		"in a tag called":               {in(`cfhttp( url="x", | );`), `method="$1"`, `url="$1"`},
		"in a tag called, no comma":     {in(`cfhttp( url="x" | );`), `method="$1"`, `url="$1"`},
		"the first in a tag called":     {in(`cfhttp( | );`), `method="$1" url="$1"`, ""},
		"on a line further in":          {in("lock name=\"l\"\n     | { x(); }"), `timeout="$1"`, `name="$1"`},
		"the header of a component":     {`component | {}`, `extends="$1"`, ""},
		"a value":                       {in(`lock name="l" type="|" { x(); }`), "exclusive readonly", "abs"},
		"a value in a tag called":       {in(`cfhttp( url="x", method="|" );`), "get post", "abs"},
		"the statement after it":        {in("param name=\"l\"\n  |"), "abs", `default="$1"`},
		"a value being written":         {in(`lock name=|`), "abs", `timeout="$1"`},
		"in the tag's block":            {in(`lock name="l" { | }`), "abs", `timeout="$1"`},
		"after the tag's block":         {in(`lock name="l" { x(); } |`), "abs", `timeout="$1"`},
		"a call of another name":        {in(`send( | );`), "abs", `method="$1"`},
		"a call inside a tag called":    {in(`cfhttp( url=abs( | ) );`), "abs", `method="$1"`},
		"a variable named like a tag":   {in(`query | = 1;`), "abs", `datasource="$1"`},
		"a member of a value":           {in(`lock name="l" x|.y`), "", `timeout="$1"`},
		"a function's name":             {`component { function | }`, "", `returntype="$1"`},
		"a comment after the tag":       {in("lock name=\"l\" /* | */ { x(); }"), "", `timeout="$1"`},
		"a string that is no attribute": {in(`x = "|";`), "", "exclusive"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTestServer()
			docURI := uri.File("/workspace/t.cfc")
			at := strings.Index(c.src, "|")
			src := c.src[:at] + c.src[at+1:]
			openDoc(t, s, docURI, src)

			line, char := parser.PositionAt(src, at)

			got, err := s.handleCompletion(t.Context(), makeCall(t, protocol.MethodTextDocumentCompletion, protocol.CompletionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
				Position:     protocol.Position{Line: uint32(line), Character: uint32(char)},
				Context:      protocol.CompletionContext{TriggerKind: protocol.CompletionTriggerKindInvoked},
			}))
			if err != nil {
				t.Fatal(err)
			}

			offered := map[string]bool{}

			list, ok := got.(*protocol.CompletionList)
			if !ok {
				t.Fatalf("completion = %T", got)
			}

			for _, item := range list.Items {
				offered[strings.ToLower(item.Label)] = true
				if text, ok := item.InsertText.Get(); ok {
					offered[strings.ToLower(text)] = true
				}
			}

			for w := range strings.FieldsSeq(c.want) {
				if !offered[w] {
					t.Errorf("%s is not offered", w)
				}
			}

			for w := range strings.FieldsSeq(c.not) {
				if offered[w] {
					t.Errorf("%s is offered", w)
				}
			}
		})
	}
}
