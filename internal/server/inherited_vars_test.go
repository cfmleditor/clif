package server

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/fileuri"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// inheritedVarsServer indexes a component that extends Mid, which extends Base.
func inheritedVarsServer(t *testing.T) (s *Server, root string) {
	t.Helper()

	root = t.TempDir()
	writeSettingsFixture(t, root, "Base.cfc", `component {
	property name="dao" inject="Dao";
	function init() {
		variables.log = 1;
		variables.opts = { deep: 1, size: 2 };
		this.pub = 1;
		var hidden = 1;
		session.who = 1;
	}
}`)
	writeSettingsFixture(t, root, "Mid.cfc", `component extends="Base" { variables.midway = 1; }`)

	s = newTestServer()
	s.References = true
	s.WorkspaceFolders = []string{root}
	s.indexWorkspace()

	return s, root
}

// openCursorDoc opens text, in which | marks the cursor, and is where the cursor is.
func openCursorDoc(t *testing.T, s *Server, u uri.URI, text string) protocol.TextDocumentPositionParams {
	t.Helper()

	before, after, _ := strings.Cut(text, "|")
	openDoc(t, s, u, before+after)

	return protocol.TextDocumentPositionParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: u},
		Position: protocol.Position{
			Line:      uint32(strings.Count(before, "\n")),
			Character: uint32(len(before) - strings.LastIndex(before, "\n") - 1),
		},
	}
}

func inheritedLocation(l protocol.Location) string {
	return fmt.Sprintf("%s:%d:%d", filepath.Base(string(l.URI)), l.Range.Start.Line+1, l.Range.Start.Character)
}

func TestAnInheritedVariableIsFound(t *testing.T) {
	s, root := inheritedVarsServer(t)
	u := fileuri.To(filepath.Join(root, "Kid.cfc"))

	for _, tt := range []struct {
		expr, def string
		refs      string
	}{
		{"variables.lo|g", "Base.cfc:4:12", "Kid.cfc:3:12 Base.cfc:4:12"},
		{"lo|g", "Base.cfc:4:12", "Kid.cfc:3:2 Base.cfc:4:12"},
		{"variables.mid|way", "Mid.cfc:1:37", "Kid.cfc:3:12 Mid.cfc:1:37"},
		{"this.pu|b", "Base.cfc:6:7", "Kid.cfc:3:7 Base.cfc:6:7"},
		{"variables.da|o", "Base.cfc:2:16", "Kid.cfc:3:12 Base.cfc:2:16"},
		{"hid|den", "", ""},
		{"local.hid|den", "", ""},
		{"session.wh|o", "", ""},
		{"local.lo|g", "", ""},
		{"save( lo|g=1 )", "", ""},
	} {
		at := openCursorDoc(t, s, u, "component extends=\"Mid\" {\nfunction f() {\n\t\t"+tt.expr+";\n}\n}")

		def, err := s.handleDefinition(t.Context(), makeCall(t, "textDocument/definition", protocol.DefinitionParams{TextDocument: at.TextDocument, Position: at.Position}))
		if err != nil {
			t.Fatal(err)
		}

		got := ""
		if loc, ok := def.(protocol.Location); ok {
			got = inheritedLocation(loc)
		}

		if got != tt.def {
			t.Errorf("definition of %s = %q, want %q", tt.expr, got, tt.def)
		}

		if strings.HasPrefix(tt.expr, "save") {
			continue
		}

		res, err := s.handleReferences(t.Context(), makeCall(t, "textDocument/references", protocol.ReferenceParams{
			TextDocument: at.TextDocument, Position: at.Position, Context: protocol.ReferenceContext{IncludeDeclaration: true},
		}))
		if err != nil {
			t.Fatal(err)
		}

		var refs []string

		locs, _ := res.([]protocol.Location)
		for _, l := range locs {
			refs = append(refs, inheritedLocation(l))
		}

		if got := strings.Join(refs, " "); got != tt.refs {
			t.Errorf("references of %s = %q, want %q", tt.expr, got, tt.refs)
		}
	}
}

func TestReferencesLeaveOutAnInheritedDeclaration(t *testing.T) {
	s, root := inheritedVarsServer(t)
	at := openCursorDoc(t, s, fileuri.To(filepath.Join(root, "Kid.cfc")), "component extends=\"Mid\" { function f() { x = variables.lo|g; } }")

	res, err := s.handleReferences(t.Context(), makeCall(t, "textDocument/references", protocol.ReferenceParams{TextDocument: at.TextDocument, Position: at.Position}))
	if err != nil {
		t.Fatal(err)
	}

	if locs, _ := res.([]protocol.Location); len(locs) != 1 || inheritedLocation(locs[0]) != "Kid.cfc:1:55" {
		t.Errorf("references without the declaration = %v", res)
	}
}

// An argument's name is no variable, whatever the file or a base calls one.
func TestANamedArgumentIsNoVariable(t *testing.T) {
	s, root := inheritedVarsServer(t)
	u := fileuri.To(filepath.Join(root, "Kid.cfc"))

	for expr, want := range map[string]string{
		"save( own|ed=1 )": "",
		"own|ed = 2":       "Kid.cfc:4:0",
		"x = own|ed":       "Kid.cfc:2:28",
	} {
		at := openCursorDoc(t, s, u, "component {\nfunction init() { variables.owned = 1; }\nfunction f() {\n"+expr+";\n}\n}")

		def, err := s.handleDefinition(t.Context(), makeCall(t, "textDocument/definition", protocol.DefinitionParams{TextDocument: at.TextDocument, Position: at.Position}))
		if err != nil {
			t.Fatal(err)
		}

		got := ""
		if loc, ok := def.(protocol.Location); ok {
			got = inheritedLocation(loc)
		}

		if got != want {
			t.Errorf("definition of %s = %q, want %q", expr, got, want)
		}
	}
}

func TestCompletionOffersInheritedVariables(t *testing.T) {
	s, root := inheritedVarsServer(t)
	u := fileuri.To(filepath.Join(root, "Kid.cfc"))

	labels := func(expr string) string {
		at := openCursorDoc(t, s, u, "component extends=\"Mid\" {\nfunction f() {\n\t\t"+expr+"|\n}\n}")

		res, err := s.handleCompletion(t.Context(), makeCall(t, "textDocument/completion", protocol.CompletionParams{
			TextDocument: at.TextDocument, Position: at.Position,
			Context: protocol.CompletionContext{TriggerKind: 2, TriggerCharacter: new(".")},
		}))
		if err != nil {
			t.Fatal(err)
		}

		list, ok := res.(*protocol.CompletionList)
		if !ok {
			t.Fatalf("completion after %s = %T", expr, res)
		}

		var out strings.Builder
		out.WriteString(" ")

		for i := range list.Items {
			out.WriteString(list.Items[i].Label + " ")
		}

		return out.String()
	}

	for expr, want := range map[string][]string{
		"variables.":      {"log", "opts", "midway", "dao"},
		"variables.opts.": {"deep", "size"},
	} {
		got := labels(expr)
		for _, w := range want {
			if strings.Count(got, " "+w+" ") != 1 {
				t.Errorf("completion after %s: want %s once, got %.200s", expr, w, got)
			}
		}

		if strings.Contains(got, " hidden ") {
			t.Errorf("completion after %s offers a local of the base", expr)
		}
	}

	// The base as it is in the editor, not as last read.
	openDoc(t, s, fileuri.To(filepath.Join(root, "Base.cfc")), "component { variables.renamed = 1; }")

	if got := labels("variables."); !strings.Contains(got, " renamed ") || strings.Contains(got, " opts ") {
		t.Errorf("completion after the base changed = %.200s", got)
	}
}

func TestAPropertyDeclaresItsVariable(t *testing.T) {
	s := newTestServer()
	s.References = true

	for _, src := range []string{
		"component {\n\tproperty name=\"dao\" inject=\"Dao\";\n\tfunction f() {\n\t\tx = variables.da|o;\n\t\tdao.go();\n\t}\n}",
		"<cfcomponent>\n<cfproperty name=\"dao\">\n<cffunction name=\"f\">\n<cfset x = variables.da|o>\n<cfset dao.go()>\n</cffunction>\n</cfcomponent>",
	} {
		at := openCursorDoc(t, s, fileuri.To(filepath.Join(t.TempDir(), "Own.cfc")), src)

		def, err := s.handleDefinition(t.Context(), makeCall(t, "textDocument/definition", protocol.DefinitionParams{TextDocument: at.TextDocument, Position: at.Position}))
		if err != nil {
			t.Fatal(err)
		}

		if loc, ok := def.(protocol.Location); !ok || loc.Range.Start.Line != 1 {
			t.Errorf("definition = %v, want the property\n%s", def, src)
		}

		for _, include := range []bool{true, false} {
			res, err := s.handleReferences(t.Context(), makeCall(t, "textDocument/references", protocol.ReferenceParams{
				TextDocument: at.TextDocument, Position: at.Position, Context: protocol.ReferenceContext{IncludeDeclaration: include},
			}))
			if err != nil {
				t.Fatal(err)
			}

			want := 2
			if include {
				want = 3
			}

			if locs, _ := res.([]protocol.Location); len(locs) != want {
				t.Errorf("references (declaration %v) = %d, want %d\n%s", include, len(locs), want, src)
			}
		}
	}
}
