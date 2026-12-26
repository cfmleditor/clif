package server

import (
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// quickFixed is src after the first quick fix whose title starts with title,
// offered for diag, is applied.
func quickFixed(t *testing.T, file, src, title string, diag *protocol.Diagnostic) (string, bool) {
	t.Helper()

	s := newTestServer()
	docURI := uri.File("/workspace/" + file)
	openDoc(t, s, docURI, src)

	actions := quickFixesFor(t, s, docURI, []protocol.Diagnostic{*diag})
	for i := range actions {
		act := &actions[i]
		if strings.HasPrefix(act.Title, title) && act.Edit != nil {
			return applyTextEdits(t, src, act.Edit.Changes[docURI]), true
		}
	}

	return "", false
}

// The diagnostic is on the attribute's name: the fix took that alone and left
// `="a"` behind, a tag that does not compile.
func TestRemoveDuplicateAttributeTakesItsValue(t *testing.T) {
	const want = "<cffunction name=\"f\">\n\t<cfargument name=\"a\" type=\"string\">\n</cffunction>\n"

	for name, dup := range map[string]string{
		"quoted":         ` name="b"`,
		"single quotes":  ` NAME = 'b'`,
		"no quotes":      ` name=b`,
		"an expression":  ` name="#f( "x y" )#"`,
		"its own line":   "\n\t\tname=\"b\"",
		"over two lines": " name=\"b\n\t\tc\"",
	} {
		t.Run(name, func(t *testing.T) {
			src := strings.Replace(want, ` type=`, dup+` type=`, 1)

			diags := structureDiagnosticsFrom(src, nil)
			if len(diags) != 1 || diagCodeString(diags[0].Code) != string(parser.ProblemDuplicateAttribute) {
				t.Fatalf("diagnostics = %+v, want one duplicate attribute", diags)
			}

			got, ok := quickFixed(t, "a.cfc", src, "Remove duplicate attribute", &diags[0])
			if !ok || got != want {
				t.Errorf("fixed = %q, want %q", got, want)
			}
		})
	}
}

// A comment among the arguments of a call written in the page is not CFML: it
// goes above the line the #...# opens on.
func TestSuppressAboveAMultiLineExpression(t *testing.T) {
	src := "<a href=\"#\">x</a>\n<div>\n\t#html.label(\n\t\tclass = \"c\",\n\t\tcontent = cb\n\t)#\n</div>\n"
	want := strings.Replace(src, "\t#html", "\t<!--- @CFLintIgnore VAR_TOO_SHORT --->\n\t#html", 1)

	got, ok := quickFixed(t, "a.cfm", src, "Suppress", &protocol.Diagnostic{
		Range:  protocol.Range{Start: protocol.Position{Line: 4, Character: 12}, End: protocol.Position{Line: 4, Character: 12}},
		Source: protocol.NewOptional("lint"),
		Code:   protocol.String("VAR_TOO_SHORT"),
	})
	if !ok || got != want {
		t.Errorf("suppressed = %q, want %q", got, want)
	}
}
