package server

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/fileuri"
	"go.lsp.dev/protocol"
)

// callLabelsAt is what completion offers at the | of text, in a file beside a
// component Mailer.
func callLabelsAt(t *testing.T, name, text string) []string {
	t.Helper()

	dir := t.TempDir()
	mailer := "component {\n\tfunction send( string recipient, string subject ) {}\n}\n"

	if err := os.WriteFile(filepath.Join(dir, "Mailer.cfc"), []byte(mailer), 0o600); err != nil {
		t.Fatal(err)
	}

	return completionLabelsAt(t, fileuri.To(filepath.Join(dir, name)), text)
}

func TestCompletionOffersArgumentNames(t *testing.T) {
	script := func(s string) string {
		return "component {\n\tfunction own( first, second ) {}\n\tfunction f() {\n\t\tvar $m = new Mailer();\n\t\t" + s + "\n\t}\n}\n"
	}
	page := func(s string) string { return "<cfset $m = new Mailer()>\n<cfoutput>\n" + s + "\n</cfoutput>\n" }

	for name, tc := range map[string]struct {
		file, text, want string
		none             bool
	}{
		"first":                {"A.cfc", script("$m.send( |"), "recipient=", false},
		"part of a name":       {"A.cfc", script("$m.send( rec| );"), "recipient=", false},
		"after one":            {"A.cfc", script("$m.send( recipient = \"a,b\", | );"), "subject=", false},
		"on the next line":     {"A.cfc", script("$m.send(\n\t\t\t|\n\t\t);"), "recipient=", false},
		"on a later line":      {"A.cfc", script("$m.send(\n\t\t\trecipient = own( 1, 2 ), // it's (\n\t\t\t|\n\t\t);"), "subject=", false},
		"own function, lines":  {"A.cfc", script("own(\n\t\t\tfirst = 1,\n\t\t\tsec|\n\t\t);"), "second=", false},
		"in text":              {"a.cfm", page("<p>it's #$m.send( | )#</p>"), "recipient=", false},
		"in an attribute":      {"a.cfm", page("<a href=\"#$m.send( | )#\">x</a>"), "recipient=", false},
		"in a script tag":      {"a.cfm", page("<script src=\"#$m.send( | )#\"></script>"), "recipient=", false},
		"attribute, lines":     {"a.cfm", page("<a href=\"#$m.send(\n\t|\n)#\">x</a>"), "recipient=", false},
		"in a string's hashes": {"A.cfc", script("x = \"it's #$m.send( | )#\";"), "recipient=", false},
		"in a cfset, lines":    {"a.cfm", page("<cfset x = $m.send(\n\trecipient = 1,\n\t|\n)>"), "subject=", false},

		"open, in another": {"A.cfc", script("own( 1, $m.send( |"), "recipient=", false},
		"open, on a line":  {"A.cfc", script("$m.send(\n\t\t\trecipient = 1,\n\t\t\t|"), "subject=", false},
		"open, in text":    {"a.cfm", page("<p>it's #$m.send( |"), "recipient=", false},

		"in a value":         {"A.cfc", script("$m.send( recipient = | );"), "subject=", true},
		"in a value, typing": {"A.cfc", script("$m.send( recipient = su| );"), "subject=", true},
		"after an operator":  {"A.cfc", script("$m.send( 1 + | );"), "recipient=", true},
		"in a struct":        {"A.cfc", script("$m.send( { a : 1, | } );"), "recipient=", true},
		"after the call":     {"A.cfc", script("$m.send( 1 );\n\t\t|"), "recipient=", true},
	} {
		t.Run(name, func(t *testing.T) {
			got := callLabelsAt(t, tc.file, tc.text)
			if slices.Contains(got, tc.want) == tc.none {
				t.Errorf("%s offered: %v, want %v (%d items)", tc.want, tc.none, !tc.none, len(got))
			}

			if !slices.Contains(got, "arrayAppend") {
				t.Error("the names an expression can hold are not offered")
			}
		})
	}
}

// Signature help shows while the call is being typed, before its bracket is
// closed.
func TestSignatureHelpOnACallNotClosedYet(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Mailer.cfc"), []byte("component {\n\tfunction send( string recipient ) {}\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, line := range []string{"m.send(", "foo( 1, m.send(", "x = \"#m.send("} {
		docURI := fileuri.To(filepath.Join(dir, "A.cfc"))
		text := "component {\n\tfunction f() {\n\t\tvar m = new Mailer();\n\t\t" + line + "\n\t\tvar after = 1;\n\t}\n}\n"

		srv := newTestServer()

		_, err := srv.handleDidOpen(t.Context(), makeCall(t, protocol.MethodTextDocumentDidOpen, protocol.DidOpenTextDocumentParams{
			TextDocument: protocol.TextDocumentItem{URI: docURI, LanguageID: "cfml", Version: 1, Text: text},
		}))
		if err != nil {
			t.Fatal(err)
		}

		got, err := srv.handleSignatureHelp(t.Context(), makeCall(t, protocol.MethodTextDocumentSignatureHelp, protocol.SignatureHelpParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
			Position:     protocol.Position{Line: 3, Character: uint32(len(line) + 2)},
		}))
		if err != nil {
			t.Fatal(err)
		}

		if help, ok := got.(*protocol.SignatureHelp); !ok || help == nil || len(help.Signatures) != 1 || !strings.Contains(help.Signatures[0].Label, "recipient") {
			t.Errorf("%s: got %+v", line, got)
		}
	}
}

// A name assigned with no var or scope is a variable all the same, and so is
// the one a tag fills.
func TestCompletionOffersNamesWrittenWithoutADeclaration(t *testing.T) {
	inFunc := "component {\n\tfunction configure() {\n\t\tsettings = {};\n\t\tvariables.service = 1;\n\t\tthis.flag = 1;\n\t\tvar mine = 1;\n\t\tmine = 2;\n\t}\n" +
		"\tfunction f() {\n\t\ttotal = 1;\n\t\tfor ( row in rows ) {}\n\t\tcfhttp( url = \"x\", result = \"reply\" );\n\t\t|\n\t}\n}\n"

	got := callLabelsAt(t, "A.cfc", inFunc)
	for _, want := range []string{"total", "row", "reply", "settings", "service", "variables.service"} {
		if !slices.Contains(got, want) {
			t.Errorf("%s is not offered in the function", want)
		}
	}

	for _, not := range []string{"mine", "url"} {
		if slices.Contains(got, not) {
			t.Errorf("%s is offered in the function", not)
		}
	}

	tags := "<cffunction name=\"f\">\n<cfquery name=\"local.rows\">x</cfquery>\n<cfset total = 1>\n<cfloop list=\"a\" item=\"part\"></cfloop>\n<cfset x = |>\n</cffunction>\n"

	got = callLabelsAt(t, "B.cfc", "<cfcomponent>\n"+tags+"</cfcomponent>\n")
	for _, want := range []string{"rows", "total", "part"} {
		if !slices.Contains(got, want) {
			t.Errorf("%s is not offered in the tag function", want)
		}
	}

	page := "<cfquery name=\"people\">x</cfquery>\n<cfsavecontent variable=\"head\">x</cfsavecontent>\n<cfset n = 1>\n<!--- <cfset gone = 1> --->\n" +
		"<cflock name=\"key\" timeout=\"1\"></cflock>\n<cfoutput>#|#</cfoutput>\n"

	got = callLabelsAt(t, "a.cfm", page)
	for _, want := range []string{"people", "head", "n"} {
		if !slices.Contains(got, want) {
			t.Errorf("%s is not offered in the page", want)
		}
	}

	for _, not := range []string{"gone", "key"} {
		if slices.Contains(got, not) {
			t.Errorf("%s is offered in the page", not)
		}
	}
}
