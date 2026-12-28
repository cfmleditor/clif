package server

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.lsp.dev/uri"
)

// TestCompletionOffersNothingInProse: a "." that ends a sentence, or a word of
// a comment, opens no list; the code around one still does.
func TestCompletionOffersNothingInProse(t *testing.T) {
	fn := func(code string) string { return "component {\n\tfunction f( rows ) {\n\t\t" + code + "\n\t}\n}\n" }
	long := strings.Repeat("// a \"<!---\" b\n", 3)

	for _, c := range []struct {
		file, src string
		offers    string // "" for nothing
	}{
		{"A.cfc", fn("// it is new |"), ""},
		{"A.cfc", fn("// the end.|"), ""},
		{"A.cfc", fn("// don't. Do it.|"), ""},
		{"A.cfc", fn("/* one. |\n */"), ""},
		{"A.cfc", fn("/* one */ |"), "len"},
		{"A.cfc", fn("/* one */|"), "len"},
		{"A.cfc", fn("// one\n\t\t|"), "len"},
		{"A.cfc", fn("x = \"http://a\" & |;"), "len"},
		{"A.cfc", fn("x = \"The end.|\";"), ""},
		{"A.cfc", fn("x = \"#rows.|#\";"), "len"},
		{"A.cfc", fn("x = rows.|"), "len"},
		{"A.cfc", fn("x = 1;") + "/* never closed |", ""},
		{"A.cfc", "/**\n * Sends mail.|\n */\ncomponent {}", ""},
		{"a.cfm", "<!--- it is <| --->", ""},
		{"a.cfm", "<!--- a <!--- b ---> c.| --->", ""},
		{"a.cfm", "<cfset a = 1>\n<!--- never closed <|", ""},
		{"a.cfm", "<!--- a ---><cfset x = |>", "len"},
		{"a.cfm", "<cfscript>x = \"<!---\";</cfscript>\n<cfset x = |>", "len"},
		{"a.cfm", "<cfscript>\n" + long + "|\n</cfscript>", "len"},
		{"a.cfm", "<cfscript>\n// it.|\n</cfscript>", ""},
		{"a.cfm", "<!-- <| -->", "cfset"},
		{"a.cfm", "<p>The end.|</p>", ""},
		{"a.cfm", "<p>The end|</p>", ""},
		{"a.cfm", "<cfoutput>#a.|#</cfoutput>", "len"},
		{"a.cfm", "<cfoutput>#foo(\n a, |\n)#</cfoutput>", "len"},
		{"a.cfm", "<cfoutput>#foo(\n a, b.|\n)#</cfoutput>", "len"},
		{"a.cfm", "<cfset f = () => b.|>", "len"},
		{"a.cfm", "<cfset f = \"a > b\" & |>", "len"},
		{"a.cfm", "<cfset f = () =>\n b.|\n>", "len"},
		{"a.cfm", "<div class=\"|\"></div>", "len"},
		{"a.cfm", "<p>See http://a.b <|", "cfset"},
		{"a.cfm", "<p>The end.|", ""},
		{"a.cfm", "x = 1;\nle|", "len"},
		{"a.cfm", "<cffunction name=\"f\" hint=\"Saves it.|\"></cffunction>", ""},
	} {
		got := callLabelsAt(t, c.file, c.src)

		switch {
		case c.offers == "" && len(got) != 0:
			t.Errorf("%s: %d items in %q", c.file, len(got), c.src)
		case c.offers != "" && !slices.ContainsFunc(got, func(l string) bool { return strings.EqualFold(l, c.offers) }):
			t.Errorf("%s: no %s among %d items in %q", c.file, c.offers, len(got), c.src)
		}
	}
}

// A cursor past the end of the document, where the editor is a change ahead,
// crashed the request.
func TestCompletionPastTheEndOfTheDocument(t *testing.T) {
	for _, name := range []string{"page.cfm", "Svc.cfc"} {
		for _, text := range []string{"", "<p>", "<cfset x = 1>\n<p>a", "<cfset x = ", "component { x = new ", "<cfinclude template=\"", "<cfoutput>#x."} {
			s := newTestServer()
			docURI := uri.File(filepath.Join(t.TempDir(), name))
			openDoc(t, s, docURI, text)

			raw, err := json.Marshal(map[string]any{
				"textDocument": map[string]any{"uri": docURI},
				"position":     map[string]any{"line": strings.Count(text, "\n"), "character": len(text) + 9},
				"context":      map[string]any{"triggerKind": 1},
			})
			if err != nil {
				t.Fatal(err)
			}

			if _, err := s.handleCompletion(t.Context(), raw); err != nil {
				t.Errorf("%s %q: %v", name, text, err)
			}
		}
	}
}
