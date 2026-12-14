package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

func declarationsAt(t *testing.T, s *Server, docURI uri.URI, line, char uint32) []protocol.Location {
	t.Helper()

	raw := makeCall(t, protocol.MethodTextDocumentDeclaration, protocol.DeclarationParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
		Position:     protocol.Position{Line: line, Character: char},
	})

	got, err := s.handleDeclaration(context.Background(), raw)
	if err != nil {
		t.Fatalf("handleDeclaration: %v", err)
	}

	switch v := got.(type) {
	case nil:
		return nil
	case protocol.Location:
		return []protocol.Location{v}
	case []protocol.Location:
		return v
	default:
		t.Fatalf("declaration answered %T", got)

		return nil
	}
}

// TestDeclarationIsWhatTheSupertypesDeclare: a method overriding its base's
// and implementing an interface's is declared by both, nearest first, whether
// the cursor is on its name or on a call that reaches it; a method nothing
// above it declares is its own declaration.
func TestDeclarationIsWhatTheSupertypesDeclare(t *testing.T) {
	dir := t.TempDir()

	files := map[string]string{
		"IGreeter.cfc": "interface {\n\tpublic string function greet();\n}\n",
		"Base.cfc":     "component implements=\"IGreeter\" {\n\tpublic string function greet() {\n\t\treturn \"\";\n\t}\n}\n",
		"Child.cfc":    "component extends=\"Base\" {\n\tpublic string function greet() {\n\t\treturn \"hi\";\n\t}\n\tpublic void function other() {}\n}\n",
		"page.cfm":     "<cfscript>\nc = new Child();\nc.greet();\nc.other();\n</cfscript>\n",
	}

	for name, src := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	s := newTestServer()
	s.WorkspaceFolders = []string{dir}

	childURI := cfpath.ToURI(filepath.Join(dir, "Child.cfc"))
	pageURI := cfpath.ToURI(filepath.Join(dir, "page.cfm"))

	// Only the child and the page are open: the base and the interface are
	// read from disk.
	openDoc(t, s, childURI, files["Child.cfc"])
	openDoc(t, s, pageURI, files["page.cfm"])

	want := []protocol.Location{
		{URI: cfpath.ToURI(filepath.Join(dir, "Base.cfc")), Range: protocol.Range{
			Start: protocol.Position{Line: 1, Character: 24}, End: protocol.Position{Line: 1, Character: 29},
		}},
		{URI: cfpath.ToURI(filepath.Join(dir, "IGreeter.cfc")), Range: protocol.Range{
			Start: protocol.Position{Line: 1, Character: 24}, End: protocol.Position{Line: 1, Character: 29},
		}},
	}

	check := func(what string, got, want []protocol.Location) {
		t.Helper()

		if len(got) != len(want) {
			t.Fatalf("%s: declarations %+v, want %+v", what, got, want)
		}

		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%s: declaration %d is %+v, want %+v", what, i, got[i], want[i])
			}
		}
	}

	check("on the method's name", declarationsAt(t, s, childURI, 1, 26), want)
	check("on a call", declarationsAt(t, s, pageURI, 2, 4), want)

	own := []protocol.Location{{URI: childURI, Range: protocol.Range{
		Start: protocol.Position{Line: 4, Character: 22}, End: protocol.Position{Line: 4, Character: 27},
	}}}

	check("a method only its component declares, on its name", declarationsAt(t, s, childURI, 4, 24), own)
	check("a method only its component declares, on a call", declarationsAt(t, s, pageURI, 3, 4), own)
}

func TestDeclarationProviderAdvertised(t *testing.T) {
	if p, _ := newTestServer().capabilities().DeclarationProvider.(protocol.Boolean); !bool(p) {
		t.Error("declarationProvider is not advertised")
	}
}
