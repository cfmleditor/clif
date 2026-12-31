package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
)

// Go-to-definition on a struct's own function called on a scope answers
// nothing, whatever component has a method of that name, and hover shows the
// built-in one. A function put in the scope is the project's. "|" is the cursor.
func TestAScopesStructFunctionIsNoComponentsMethod(t *testing.T) {
	for code, want := range map[string]bool{
		`server.key|Exists( "lucee" )`:                           false,
		`application.key|Exists( "x" )`:                          false,
		`url.key|Exists( "x" )`:                                  false,
		`arguments.key|Exists( "x" )`:                            false,
		`svc.key|Exists( "x" )`:                                  true,
		`request.sen|dMail()`:                                    true,
		`variables.keyExists = svc; variables.key|Exists( "x" )`: true,
	} {
		dir := t.TempDir()
		s := newTestServer()
		s.GlobalFunctionResolution = true

		text := "component {\n\tfunction keyExists( mine ) {}\n\tfunction sendMail() {}\n}"

		file := filepath.Join(dir, "Buffer.cfc")
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}

		openDoc(t, s, path.ToURI(file), text)

		src := "component {\n\tfunction f( svc ) {\n\t\t" + strings.Replace(code, "|", "", 1) + ";\n\t}\n}"
		docURI := path.ToURI(filepath.Join(dir, "A.cfc"))
		openDoc(t, s, docURI, src)

		at := map[string]any{
			"textDocument": map[string]any{"uri": string(docURI)},
			"position":     map[string]any{"line": 2, "character": 2 + strings.IndexByte(code, '|')},
		}

		got, err := s.handleDefinition(t.Context(), makeCall(t, "textDocument/definition", at))
		if err != nil {
			t.Fatal(err)
		}

		if (got != nil) != want {
			t.Errorf("%s: definition %v, want one: %v", code, got, want)
		}

		hover, err := s.handleHover(t.Context(), makeCall(t, "textDocument/hover", at))
		if err != nil {
			t.Fatal(err)
		}

		h, _ := hover.(*protocol.Hover)
		if !want && (h == nil || strings.Contains(string(makeCall(t, "x", h)), " mine")) {
			t.Errorf("%s: hover %s", code, makeCall(t, "x", h))
		}
	}
}

// The callers of an inherited method include `this.view()` in a function with
// an argument of that name, and a call hierarchy item's range holds the whole
// function, one written on a line of its own too.
func TestCallHierarchyOfThisAndOfAOneLineFunction(t *testing.T) {
	dir := t.TempDir()
	s := newTestServer()
	s.workspaceRoots = []string{dir}

	files := map[string]string{
		"Base.cfc": "component {\n\tfunction view( name ) {}\n}",
		"Page.cfc": "component extends=\"Base\" {\n\tfunction render( view ) { return this.view( \"a\" ); }\n}",
	}
	for name, text := range files {
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}

		openDoc(t, s, path.ToURI(file), text)
	}

	base := prepareCallHierarchy(t, s, path.ToURI(filepath.Join(dir, "Base.cfc")), protocol.Position{Line: 1, Character: 11})
	if len(base) != 1 {
		t.Fatalf("prepared %v", base)
	}

	in := incomingCalls(t, s, &base[0])
	if len(in) != 1 || in[0].From.Name != "render" {
		t.Fatalf("callers of view: %+v", in)
	}

	line := strings.Split(files["Page.cfc"], "\n")[1]
	if end := in[0].From.Range.End; int(end.Line) != 1 || int(end.Character) != len(line) {
		t.Errorf("render ends at %v, want the end of its line, %d", end, len(line))
	}
}
