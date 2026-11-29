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

// Go-to-definition on a method called on another call's result,
// `app.getHelper( name = "a" ).doIt()`, answers what the batch scan answers.
// It used to ask only the componentResolvers what `getHelper( … )` returns,
// so with no rule for it (here, none at all) it answered nothing, while
// `clif unresolved` typed the call by getHelper's declared return type.
func TestDefinitionOnACallResultUsesTheCallsReturnType(t *testing.T) {
	dir := t.TempDir()

	files := map[string]string{
		"lib/App.cfc":    "component {\n\tlib.Helper function getHelper(string name) { return new lib.Helper(); }\n}\n",
		"lib/Helper.cfc": "component {\n\tfunction doIt() { return 1; }\n}\n",
		"lib/Caller.cfc": "component {\n\tfunction c() {\n\t\tvar app = new lib.App();\n\t\treturn app.getHelper(name=\"a\").doIt();\n\t}\n}\n",
	}
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	cfpath.InvalidateAppMappingsCache()

	s := newTestServer()
	s.WorkspaceFolders = []string{dir}

	docURI := uri.File(filepath.Join(dir, "lib", "Caller.cfc"))
	open := mustJSON(t, protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{URI: docURI, LanguageID: "cfml", Version: 1, Text: files["lib/Caller.cfc"]},
	})

	if _, err := s.handleDidOpen(context.Background(), open); err != nil {
		t.Fatal(err)
	}

	res, err := s.handleDefinition(context.Background(), mustJSON(t, protocol.DefinitionParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
		Position:     protocol.Position{Line: 3, Character: 36}, // on doIt
	}))
	if err != nil {
		t.Fatal(err)
	}

	loc, ok := res.(protocol.Location)
	if want := cfpath.ToURI(filepath.Join(dir, "lib", "Helper.cfc")); !ok || loc.URI != want {
		t.Errorf("definition = %#v, want %s", res, want)
	}
}
