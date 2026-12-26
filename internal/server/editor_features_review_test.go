package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// linkedText is the text of the two tag names linked at the "|" in src, and of
// the page between them.
func linkedText(src string) (between string, ok bool) {
	at := strings.IndexByte(src, '|')
	src = src[:at] + src[at+1:]

	pr := parser.Parse("file:///a.cfm", src)

	open, closing, ok := findLinkedTagPair(regionsOf(pr, src), at)
	if !ok {
		return "", false
	}

	return src[open[0]:closing[1]], true
}

func TestLinkedTagsAroundCFMLInATag(t *testing.T) {
	for src, want := range map[string]string{
		`<ul><l|i <cfif a>class="x"</cfif>>y</li></ul>`:                                   `li <cfif a>class="x"</cfif>>y</li`,
		`<cfif x><l|i class="a <cfif y gt 0>b</cfif>">z</li></cfif>`:                      `li class="a <cfif y gt 0>b</cfif>">z</li`,
		`<c|fif x><li class="a <cfif y>b</cfif>">z</li></cfif>`:                           `cfif x><li class="a <cfif y>b</cfif>">z</li></cfif`,
		`<cfoutput><d|iv>#f( pre="<div class=""a"">" )#</div></cfoutput>`:                 `div>#f( pre="<div class=""a"">" )#</div`,
		`<cfif x><d|iv><!--- a <!--- b ---> <div> ---></div></cfif>`:                      `div><!--- a <!--- b ---> <div> ---></div`,
		`<h|1>no CFML in this page</h1>`:                                                  `h1>no CFML in this page</h1`,
		`<cfif x><d|iv style="color:#fff;">a</div><div style="color:#000;"></div></cfif>`: `div style="color:#fff;">a</div`,
	} {
		if got, ok := linkedText(src); !ok || got != want {
			t.Errorf("%s\n got %q\nwant %q", src, got, want)
		}
	}
}

func TestSelectionStopsAtTheRightClosingTag(t *testing.T) {
	src := "<cfif a>\n<li class=\"x <cfif b>y</cfif>\">#f(\n1 )#</li>\n</cfif>"

	pr := parser.Parse("file:///a.cfm", src)

	var got []string
	for _, sp := range collectSelectionSpans(regionsOf(pr, src)) {
		got = append(got, src[sp.start:sp.end])
	}

	for _, want := range []string{src, "<cfif b>y</cfif>", "#f(\n1 )#", src[strings.Index(src, "<li"):strings.Index(src, "</li>")] + "</li>"} {
		if !slices.Contains(got, want) {
			t.Errorf("no selection of %q in %q", want, got)
		}
	}
}

// tokenWords is each semantic token of src as "word:type".
func tokenWords(t *testing.T, name, src string) string {
	t.Helper()

	pr := parser.Parse(uri.URI("file:///"+name), src)
	data := computeSemanticTokens(src, "/"+name, pr, nil)
	lines := strings.Split(src, "\n")

	var (
		out       []string
		line, col uint32
	)

	for i := 0; i+4 < len(data); i += 5 {
		if data[i] > 0 {
			line, col = line+data[i], 0
		}

		col += data[i+1]
		out = append(out, lines[line][col:col+data[i+2]]+":"+semanticTokensLegend.TokenTypes[data[i+3]])
	}

	return strings.Join(out, " ")
}

func TestSemanticTokensLeaveLabelsAlone(t *testing.T) {
	for src, want := range map[string]string{
		"component {\n function f( id ) {\n  g( id = id );\n }\n}":                  "f:method id:parameter g:function id:parameter",
		"component {\n function f( id ) {\n  x = { id: id, b: 1 };\n }\n}":          "f:method id:parameter id:parameter",
		"component {\n function f( id ) {\n  throw( type = id, id = 1 );\n }\n}":    "f:method id:parameter id:parameter",
		"component {\n function f( id ) {\n  for ( id = 1; id < 2; ) {}\n }\n}":     "f:method id:parameter id:parameter id:parameter",
		"component {\n function f( id = 1 ) {\n  if ( id == 2 ) {}\n }\n}":          "f:method id:parameter id:parameter",
		"<cfcomponent>\n<!--- <!--- a ---> <cfset len( 1 )> --->\n</cfcomponent>\n": "",
	} {
		if got := tokenWords(t, "a.cfc", src); got != want {
			t.Errorf("%q:\n got %s\nwant %s", src, got, want)
		}
	}
}

func signatureAt(t *testing.T, s *Server, docURI uri.URI, src string) string {
	t.Helper()

	at := strings.IndexByte(src, '|')
	src = src[:at] + src[at+1:]
	openDoc(t, s, docURI, src)

	line, char := parser.PositionAt(src, at)

	in, err := json.Marshal(map[string]any{
		"textDocument": map[string]any{"uri": docURI}, "position": map[string]int{"line": line, "character": char},
	})
	if err != nil {
		t.Fatal(err)
	}

	got, err := s.handleSignatureHelp(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}

	help, _ := got.(*protocol.SignatureHelp)
	if help == nil {
		return ""
	}

	return help.Signatures[0].Label
}

// `new Env( e )` was taken for this file's own env().
func TestSignatureOfAConstructor(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Env.cfc"), []byte("component { function init( required struct raw ) {} }"), 0o600); err != nil {
		t.Fatal(err)
	}

	docURI := fileuri.To(filepath.Join(dir, "A.cfc"))

	for call, want := range map[string]string{
		"new Env( |e )":  "init(required struct raw)",
		"new Gone( |e )": "",
		"env( |e )":      "env(a)",
	} {
		src := "component {\n function env( a ) {\n  return " + call + ";\n }\n function gone( b ) {}\n}\n"
		if got := signatureAt(t, newTestServer(), docURI, src); got != want {
			t.Errorf("%s: got %q, want %q", call, got, want)
		}
	}
}

func TestDocumentLinksNameFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "list.cfm"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	docURI := fileuri.To(filepath.Join(dir, "a.cfm"))
	src := `<cfset x = 1><a href="javascript:void(0)"><a href="mailto:a@b.c"><a href="//cdn.example.com/a.css"><a href="./"><a href="list.cfm?page=2">`

	var got []string
	for _, l := range parser.ExtractLinks(src) {
		got = append(got, l.Path)
	}

	if want := []string{"./", "list.cfm?page=2"}; !slices.Equal(got, want) {
		t.Errorf("links = %q, want %q", got, want)
	}

	s := newTestServer()

	for path, want := range map[string]string{"./": "", "list.cfm?page=2": string(fileuri.To(filepath.Join(dir, "list.cfm")))} {
		in, err := json.Marshal(map[string]any{
			"range": protocol.Range{}, "data": map[string]string{"path": path, "uri": string(docURI)},
		})
		if err != nil {
			t.Fatal(err)
		}

		res, err := s.handleDocumentLinkResolve(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}

		link, ok := res.(protocol.DocumentLink)
		if !ok {
			t.Fatalf("resolved to %T", res)
		}

		target := ""
		if link.Target != nil {
			target = string(*link.Target)
		}

		if target != want {
			t.Errorf("%s opens %q, want %q", path, target, want)
		}
	}
}

// `next( x )` on an argument that holds a function is not another file's next().
func TestNoArgumentNamesForAVariableThatHoldsAFunction(t *testing.T) {
	s := newTestServer()
	s.Features.InlayHints = true
	s.Features.InlayHintsParameterNames = true

	s.index.IndexFile("file:///w/Library.cfc", "component { function nextUp( pattern ) {} }")

	hints := func(arg string) int {
		src := "component {\n function handle( " + arg + " ) {\n  return nextUp( 1 );\n }\n}\n"
		docURI := uri.URI("file:///w/" + arg + ".cfc")
		openDoc(t, s, docURI, src)

		return len(s.parameterInlayHints(docURI, src, protocol.Range{End: protocol.Position{Line: 9}}, false))
	}

	if n := hints("other"); n != 1 {
		t.Errorf("%d hints for the one nextUp() there is, want 1", n)
	}

	if n := hints("nextUp"); n != 0 {
		t.Errorf("%d hints for the argument nextUp, want 0", n)
	}
}
