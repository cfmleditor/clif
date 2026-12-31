package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.lsp.dev/protocol"

	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/path"
)

// A definition lands on the name it is asked for: an argument whose name="…"
// is on a later line than its <cfargument, and a variable in a link's query
// string, which opened the page linked to. "|" is the cursor, "[" where the
// definition is.
func TestADefinitionLandsOnTheName(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.cfm"), []byte("page"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, src := range []string{
		"<cffunction name=\"f\" hint=\"the name\nof it\"><cfargument\n\tname=\"[name\" type=\"string\"><cfreturn arguments.n|ame></cffunction>",
		"<cffunction name=\"f\"><cfargument hint=\"é name\" name=\"[name\"><cfreturn n|ame></cffunction>",
		"<cfset [path = 1>\n<cfoutput><a href=\"index.cfm?p=#encodeForUrl( pa|th )#\">x</a></cfoutput>",
		"[<cfset path = 1>\n<cfoutput><a href=\"index.cfm?pa|th=1&p=#path#\">x</a></cfoutput>",
	} {
		s := newTestServer()
		docURI := path.ToURI(filepath.Join(dir, "a.cfm"))
		want := strings.IndexByte(src, '[')
		at := strings.IndexByte(src, '|') - 1
		text := strings.NewReplacer("[", "", "|", "").Replace(src)
		openDoc(t, s, docURI, text)

		line, _ := parser.PositionAt(text, at)
		start := strings.LastIndexByte(text[:at], '\n') + 1

		v, err := s.handleDefinition(t.Context(), mustMarshal(map[string]any{
			"textDocument": map[string]any{"uri": docURI},
			"position":     map[string]any{"line": line, "character": utf16Len(text[start:at])},
		}))
		if err != nil {
			t.Fatal(err)
		}

		var got protocol.Location
		if err := json.Unmarshal(mustMarshal(v), &got); err != nil {
			t.Fatalf("%s: %s", src, mustMarshal(v))
		}

		// The page itself, where the query string is text.
		if want == 0 {
			if !strings.HasSuffix(string(got.URI), "/index.cfm") {
				t.Errorf("%s: went to %s", src, got.URI)
			}

			continue
		}

		wantLine := strings.Count(text[:want], "\n")
		wantChar := utf16Len(text[strings.LastIndexByte(text[:want], '\n')+1 : want])

		if got.URI != docURI || int(got.Range.Start.Line) != wantLine || got.Range.Start.Character != wantChar {
			t.Errorf("%s: went to %s %v, want %d:%d", src, filepath.Base(string(got.URI)), got.Range, wantLine, wantChar)
		}
	}
}

// An inherited method with a scope's name was taken for the scope, and left out.
func TestCompletionOffersAnInheritedMethodNamedAsAScope(t *testing.T) {
	dir := t.TempDir()

	base, src := filepath.Join(dir, "Base.cfc"), "component {\n\tfunction session() {}\n}"
	if err := os.WriteFile(base, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	s := newTestServer()
	openDoc(t, s, path.ToURI(base), src)

	docURI := path.ToURI(filepath.Join(dir, "A.cfc"))
	openDoc(t, s, docURI, "component extends=\"Base\" {\n\tfunction f() {\n\t\t\n\t}\n}")

	got, err := s.handleCompletion(t.Context(), mustMarshal(map[string]any{
		"textDocument": map[string]any{"uri": docURI},
		"position":     map[string]any{"line": 2, "character": 2},
		"context":      map[string]any{"triggerKind": 1},
	}))
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(mustMarshal(got)), `"label":"session"`) {
		t.Error("session() is not offered")
	}
}
