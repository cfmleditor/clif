package server

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"go.lsp.dev/uri"
)

// A file open and not saved yet is searched like the ones on disk: a rename of
// its method changed the declaration and left the calls.
func TestARenameReachesFilesNotSavedYet(t *testing.T) {
	const src = "component {\n\tfunction visit( n ){\n\t\treturn n ? visit( n - 1 ) : 0;\n\t}\n}\n"

	for _, saved := range []bool{true, false} {
		dir := t.TempDir()
		srv := newTestServer()
		srv.WorkspaceFolders = []string{dir}

		svc := filepath.Join(dir, "Svc.cfc")
		if saved {
			writeTestFile(t, svc, src)
		}

		openDoc(t, srv, uri.File(svc), src)
		openDoc(t, srv, uri.File(filepath.Join(dir, "sub", "new.cfm")), "<cfset s = new Svc()>\n<cfset s.visit( 2 )>\n")
		openDoc(t, srv, uri.File(filepath.Join(dir, "vendor", "new.cfm")), "<cfset s = new Svc()>\n<cfset s.visit( 2 )>\n")

		raw, err := json.Marshal(map[string]any{
			"textDocument": map[string]any{"uri": uri.File(svc)},
			"position":     map[string]any{"line": 1, "character": 11},
			"newName":      "walk",
		})
		if err != nil {
			t.Fatal(err)
		}

		got, err := srv.handleRename(t.Context(), raw)
		if err != nil {
			t.Fatal(err)
		}

		text, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}

		// The declaration, the call in it, and the new page's; vendor is left out.
		if n := strings.Count(string(text), `"walk"`); n != 3 {
			t.Errorf("saved %v: %d edits, want 3: %s", saved, n, text)
		}
	}
}
