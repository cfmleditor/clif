package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/fileuri"
)

// callFeatures opens src, which has a ¦ at the cursor, in a workspace of files,
// and answers with what hover, go to definition and signature help say there.
// Signature help is asked inside the parentheses after the cursor.
func callFeatures(t *testing.T, files map[string]string, src string) (hover, definition, signature string) {
	t.Helper()

	dir := t.TempDir()

	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	srv := newTestServer()
	srv.WorkspaceFolders = []string{dir}
	srv.GlobalFunctionResolution = true
	srv.indexWorkspace()

	at := strings.Index(src, "¦")
	content := src[:at] + src[at+len("¦"):]
	docURI := fileuri.To(filepath.Join(dir, "Use.cfc"))
	openDoc(t, srv, docURI, content)

	ask := func(handle func(params []byte) (any, error), off int) string {
		start := strings.LastIndexByte(content[:off], '\n') + 1

		v, err := handle(fmt.Appendf(nil, `{"textDocument":{"uri":%q},"position":{"line":%d,"character":%d}}`,
			docURI, strings.Count(content[:off], "\n"), off-start))
		if err != nil {
			t.Fatal(err)
		}

		out, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}

		return string(out)
	}

	hover = ask(func(p []byte) (any, error) { return srv.handleHover(t.Context(), p) }, at)
	definition = ask(func(p []byte) (any, error) { return srv.handleDefinition(t.Context(), p) }, at)

	if open := strings.IndexByte(content[at:], '('); open >= 0 {
		signature = ask(func(p []byte) (any, error) { return srv.handleSignatureHelp(t.Context(), p) }, at+open+1)
	}

	return hover, definition, signature
}

func TestHoverOnAWordThatIsNoCall(t *testing.T) {
	files := map[string]string{"Other.cfc": "component { function root( a ) {} }"}

	for name, c := range map[string]struct{ src, want string }{
		"a variable with a built-in's name":     {"component {\n function f() {\n  var left = 1;\n  return ¦left;\n }\n}", "var left = 1"},
		"a key with another file's function":    {"component {\n function f() {\n  return url.¦root;\n }\n}", ""},
		"a word of a comment":                   {"component {\n // the ¦root of it\n function f() {}\n}", ""},
		"a word of a string":                    {"component {\n function f() { return \"¦root\"; }\n}", ""},
		"a variable named like a function here": {"component {\n function total() {}\n function f() {\n  var total = 1;\n  return ¦total;\n }\n}", "var total = 1"},
		"a function here, passed as a value":    {"component {\n function save( id ) {}\n function f( rows ) {\n  arrayEach( rows, ¦save );\n }\n}", "function save(any id)"},
		"a built-in that is called":             {"component {\n function f( s ) {\n  return ¦left( s, 1 );\n }\n}", "left("},
		"the only function of its name, called": {"component {\n function f() {\n  return x.¦root( 1 );\n }\n}", "function root(any a)"},
		"a tag":                                 {"<¦cfoutput>#now()#</cfoutput>", "cfoutput"},
	} {
		t.Run(name, func(t *testing.T) {
			got, _, _ := callFeatures(t, files, c.src)
			if c.want == "" && got != "null" || !strings.Contains(strings.ToLower(got), c.want) {
				t.Errorf("hover = %s, want %q", got, c.want)
			}
		})
	}
}

func TestACallOnAnUnknownReceiverIsNotThisFilesFunction(t *testing.T) {
	files := map[string]string{"A.cfc": "component { function save( a ) {} }", "B.cfc": "component { function save( b ) {} }"}

	for name, call := range map[string]string{
		"on a line of its own":  "x.go( 1 )\n   .¦save( 1 );",
		"after safe navigation": "x?.¦save( 1 );",
		"on a string":           "\"a\".¦save( 1 );",
		"on a name":             "x.¦save( 1 );",
	} {
		t.Run(name, func(t *testing.T) {
			hover, definition, signature := callFeatures(t, files, "component {\n function save( mine ) {}\n function f( x ) {\n  "+call+"\n }\n}")

			if hover != "null" || signature != "null" {
				t.Errorf("hover = %s, signature = %s, want none: three files have a save()", hover, signature)
			}

			// Each save() is offered, this file's last.
			if !strings.HasPrefix(definition, "[") {
				t.Errorf("definition = %s, want every save()", definition)
			}
		})
	}
}

func TestACallbackParameterIsFollowedInTheEditor(t *testing.T) {
	files := map[string]string{
		"Item.cfc":  "component { function save( id ) {} }",
		"Other.cfc": "component { function save( other ) {} }",
	}

	for name, body := range map[string]string{
		"a function":        "variables.items.each( function( key, item ){ item.¦save( 1 ); } );",
		"through its scope": "variables.items.each( function( key, item ){ arguments.item.¦save( 1 ); } );",
		"an arrow":          "variables.items.each( ( key, item ) => item.¦save( 1 ) );",
	} {
		t.Run(name, func(t *testing.T) {
			hover, definition, signature := callFeatures(t, files,
				"component {\n function init() { variables.items = {}; }\n function add( k ) { variables.items[ k ] = new Item(); }\n function f() {\n  "+body+"\n }\n}")

			if !strings.Contains(hover, "any id") || !strings.Contains(definition, "Item.cfc") || !strings.Contains(signature, "save(id)") {
				t.Errorf("hover = %s\ndefinition = %s\nsignature = %s\nwant Item.save( id )", hover, definition, signature)
			}
		})
	}
}

func TestNamesCallbackParameter(t *testing.T) {
	for text, want := range map[string]bool{
		"x.each( function( a, Item ){ ":     true,
		"x.each( ( a, item ) => ":           true,
		"x.each( item => ":                  true,
		"function( required any item = 1 ":  true,
		"x.each( function( items ){ item":   false,
		"var item = f( a );":                false,
		"myfunction( item )":                false,
		"var item = 1; x.map( ( a ) => a )": false,
		"items; each( item, 1 )":            false,
	} {
		if got := namesCallbackParameter(text, "item"); got != want {
			t.Errorf("namesCallbackParameter(%q) = %v, want %v", text, got, want)
		}
	}
}
