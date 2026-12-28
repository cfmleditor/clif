package server

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"strings"
	"testing"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// atCursor opens src, whose `|` is the cursor, beside a component that has a
// function of every name the tests call, and returns the request there.
func atCursor(t *testing.T, src string) (*Server, []byte) {
	t.Helper()

	srv := newTestServer()
	srv.Features.VariableDefinitions = true
	srv.GlobalFunctionResolution = true

	other := "component {\nfunction callback( wrong ) {}\nfunction logIt( wrong ) {}\nfunction own( wrong ) {}\n}"
	srv.index.IndexFile("file:///Other.cfc", other)

	at := strings.IndexByte(src, '|')
	content := src[:at] + src[at+1:]

	const docURI = uri.URI("file:///Uses.cfc")

	srv.setDocument(docURI, content)
	srv.index.IndexFile(docURI, content)
	srv.reparseDocument(docURI, content)

	params, err := json.Marshal(protocol.TextDocumentPositionParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
		Position: protocol.Position{
			Line:      uint32(strings.Count(content[:at], "\n")),
			Character: uint32(at - (strings.LastIndexByte(content[:at], '\n') + 1)),
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	return srv, params
}

// A call of a variable that holds a function is of that variable, not of a
// function elsewhere that has its name.
func TestACalledVariableIsNotAFunctionElsewhere(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ src, want, hover string }{
		"an argument":            {"component {\nfunction f( callback ) {\ncall|back( 1 );\n}\n}", "1:12", "callback"},
		"through its scope":      {"component {\nfunction f( callback ) {\narguments.call|back( 1 );\n}\n}", "1:12", "callback"},
		"a local":                {"component {\nfunction f() {\nvar logIt = ( m ) => m;\nlog|It( 1 );\n}\n}", "2:4", "var logIt = ( m ) => m"},
		"a callback's parameter": {"component {\nfunction f() {\nrows.each( function( callback ) {\ncall|back( 1 );\n} );\n}\n}", "2:21", "callback"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			srv, params := atCursor(t, tc.src)

			def, err := srv.handleDefinition(context.Background(), params)
			if err != nil {
				t.Fatal(err)
			}

			loc, ok := def.(protocol.Location)
			if !ok || loc.URI != "file:///Uses.cfc" || fmt.Sprintf("%d:%d", loc.Range.Start.Line, loc.Range.Start.Character) != tc.want {
				t.Errorf("definition is %v, want the variable at %s", def, tc.want)
			}

			if h, err := srv.handleHover(context.Background(), params); err != nil || shownHover(h) != "```cfs\n"+tc.hover+"\n```" {
				t.Errorf("hover describes %q (%v), want the variable", shownHover(h), err)
			}

			// Signature help is asked for inside the parentheses.
			srv, params = atCursor(t, strings.Replace(strings.Replace(tc.src, "|", "", 1), "( 1 )", "( |1 )", 1))
			if h, err := srv.handleSignatureHelp(context.Background(), params); err != nil || h != nil {
				t.Errorf("signature help shows %v (%v), want nothing", h, err)
			}
		})
	}
}

// An argument that shares its name with one of the file's functions does not
// take the function's calls.
func TestACallOfTheFilesOwnFunctionStaysOne(t *testing.T) {
	t.Parallel()

	srv, params := atCursor(t, "component {\nfunction own( a ) {}\nfunction f( own ) {\no|wn( 1 );\n}\n}")

	def, err := srv.handleDefinition(context.Background(), params)
	if err != nil {
		t.Fatal(err)
	}

	loc, ok := def.(protocol.Location)
	if !ok || loc.Range.Start.Line != 1 {
		t.Errorf("definition is %v, want own() on line 1", def)
	}
}

// `component=x` and `type=x` in a call name an argument, whose value is a
// variable and not a component's path.
func TestAVariablePassedAsComponentIsAVariable(t *testing.T) {
	t.Parallel()

	for _, arg := range []string{"component=ha|ndler", "contentType=ha|ndler", "type = ha|ndler"} {
		srv, params := atCursor(t, "component {\nfunction f() {\nvar handler = 1;\nadd( "+arg+" );\n}\n}")
		srv.References = true

		def, err := srv.handleDefinition(context.Background(), params)
		if err != nil {
			t.Fatal(err)
		}

		loc, ok := def.(protocol.Location)
		if !ok || loc.Range.Start.Line != 2 {
			t.Errorf("%s: definition is %v, want line 2", arg, def)
		}

		refs, err := srv.handleReferences(context.Background(), params)
		if err != nil {
			t.Fatal(err)
		}

		if locs, _ := refs.([]protocol.Location); len(locs) != 1 {
			t.Errorf("%s: references are %v, want the use without the declaration", arg, refs)
		}
	}
}

// `for ( local.row in rows )` declares row.
func TestALoopVariableOfLocalIsDeclared(t *testing.T) {
	t.Parallel()

	srv, params := atCursor(t, "component {\nfunction f() {\nfor ( local.row in rows ) {\nsave( ro|w );\n}\n}\n}")

	def, err := srv.handleDefinition(context.Background(), params)
	if err != nil {
		t.Fatal(err)
	}

	loc, ok := def.(protocol.Location)
	if !ok || loc.Range.Start.Line != 2 || loc.Range.Start.Character != 12 {
		t.Errorf("definition is %v, want 2:12", def)
	}
}

// A variable written in a path, `href="#base#/site.css"`, is not the path.
func TestAVariableInAPathIsAVariable(t *testing.T) {
	t.Parallel()

	srv, params := atCursor(t, "component {\nfunction f() {\nvar base = 1;\nreturn '<link href=\"#ba|se#/site.css\">';\n}\n}")

	def, err := srv.handleDefinition(context.Background(), params)
	if err != nil {
		t.Fatal(err)
	}

	loc, ok := def.(protocol.Location)
	if !ok || loc.Range.Start.Line != 2 {
		t.Errorf("definition is %v, want line 2", def)
	}
}
