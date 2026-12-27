package server

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"go.lsp.dev/protocol"

	cfpath "github.com/cfmleditor/clif/internal/path"
)

// TestATypedGtKeepsTheOneAroundIt: `|` is the cursor, just after the `>` typed.
// The next `>` goes only when it is a second one for the same tag.
func TestATypedGtKeepsTheOneAroundIt(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		{"<div>|>", "<div>"},
		{"<cfif x>| >", "<cfif x>"},
		{"<!--- a --->|>", "<!--- a --->"},
		{"<a title=\"a > b\">|>", "<a title=\"a > b\">"},
		{"<option <cfif x> selected</cfif>|>", ""},
		{"<option <cfif x> selected</cfif>|>>", "<option <cfif x> selected</cfif>>"},
		{"<input <cfif x>|>", ""},
		{"<a href=\"<cfif x>|>\">", "<a href=\"<cfif x>\">"},
		{"<cfset f = () =>|>", ""},
		{"<cfset f = () =>| >", ""},
		{"x = a < b && c >| > d;", ""},
	} {
		before, after, _ := strings.Cut(tc.text, "|")
		line := before + after
		got := ""

		for _, e := range onTypeEdits(line, 0, len(before)) {
			got = line[:e.Range.Start.Character] + e.NewText + line[e.Range.End.Character:]
		}

		if got != tc.want {
			t.Errorf("%s: %q, want %q", tc.text, got, tc.want)
		}
	}

	for _, tc := range []struct {
		text string
		want bool
	}{
		{"<cfif >| x>", true},
		{"<option <cfif x>| value=1>", false},
		{"<cfset f = () =>| 1>", false},
	} {
		before, after, _ := strings.Cut(tc.text, "|")
		if got := acceptCloseTag(before+after, 0, len(before)); got != tc.want {
			t.Errorf("close tag offered at %s: %v, want %v", tc.text, got, tc.want)
		}
	}

	if acceptDuplicateGt("<option <cfif x>>", 0, 17) {
		t.Error("the option's own > offered for removal")
	}
}

func TestDocBlockExpandsOnlyWhereOneCanStart(t *testing.T) {
	for _, tc := range []struct{ name, text, want string }{
		{"an existing block", "component {\n\t/**\n\t * Hi\n\t */\n\tfunction a(b) {}\n}", ""},
		{"a glob", "component {\n\tx = \"src/**\";\n\tfunction a(b) {}\n}", ""},
		{"page text", "<cfcomponent>\n<p>src/**</p>\n</cfcomponent>", ""},
		{"tag component", "<cfcomponent>\n\t/**\n\t<cffunction name=\"a\"></cffunction>\n</cfcomponent>", "function"},
		{"abstract component", "\n/**\nabstract component {\n}", "component"},
		{"final property", "component {\n\t/**\n\tfinal property string foo;\n}", "property"},
		{"array return type", "component {\n\t/**\n\tstruct[] function a(b) {}\n}", "function"},
	} {
		at := strings.Index(tc.text, "/**") + 3
		line := strings.Count(tc.text[:at], "\n")
		char := at - strings.LastIndexByte(tc.text[:at], '\n') - 1

		got := ""

		for _, item := range docCompletion(t, newTestServer(), tc.text, uint32(line), uint32(char)) {
			if item.Label == "/** */" {
				_, got, _ = strings.Cut(textEdit(t, item.TextEdit).NewText, "Undocumented ")
				got, _, _ = strings.Cut(got, "}")
			}
		}

		if got != tc.want {
			t.Errorf("%s: a block for %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestSignatureHelpAnswersForTheCallTheCursorIsAnArgumentOf: not for the call a
// callback is given to while its body is written, nor for a declaration, and a
// built-in called on a value takes no argument for that value.
func TestSignatureHelpAnswersForTheCallTheCursorIsAnArgumentOf(t *testing.T) {
	root := t.TempDir()
	srv := newTestServer()

	for i, tc := range []struct{ text, want string }{
		{"x = arrayMap(a, function(e) { return e|; });", ""},
		{"x = arrayMap(a, (e) => { return e|; });", ""},
		{"x = arrayMap(a, function(e) { return left(e, |); });", "number count"},
		{"greet({who: |});", "who"},
		{"function inner(a, b|) {}", ""},
		{"function inner(a, b=left(a, |)) {}", "number count"},
		{"x = arrayMap(a, function(e|) {});", ""},
		{"x = name.left(|);", "number count"},
		{"x = name.find(|);", "string substring"},
		{"x = when.dateAdd(\"d\", |);", "number number"},
		{"x = left(name, |);", "number count"},
		{"x = name.hash(|);", "string algorithm"},
	} {
		text := "component {\n\tfunction greet(who) {}\n\tfunction run(a, name, when) {\n\t\t" + tc.text + "\n\t}\n}"
		before, after, _ := strings.Cut(text, "|")
		docURI := cfpath.ToURI(filepath.Join(root, string(rune('a'+i))+".cfc"))
		openDoc(t, srv, docURI, before+after)

		res, err := srv.handleSignatureHelp(context.Background(), makeCall(t, protocol.MethodTextDocumentSignatureHelp, protocol.SignatureHelpParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
			Position:     protocol.Position{Line: 3, Character: uint32(len(before) - strings.LastIndexByte(before, '\n') - 1)},
		}))
		if err != nil {
			t.Fatal(err)
		}

		got := ""

		if help, ok := res.(*protocol.SignatureHelp); ok && help != nil {
			n, _ := help.ActiveParameter.Get()
			if label, ok := help.Signatures[0].Parameters[n].Label.(protocol.String); ok {
				got = string(label)
			}
		}

		if got != tc.want {
			t.Errorf("%s: %q, want %q", tc.text, got, tc.want)
		}
	}
}
