package server

import (
	"slices"
	"strings"
	"testing"
	"time"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// typeOver replaces what the document has between the two marks' columns on line.
func typeOver(t *testing.T, s *Server, doc uri.URI, line, from, to int, text string) {
	t.Helper()

	_, err := s.handleDidChange(t.Context(), makeCall(t, "", map[string]any{
		"textDocument": map[string]any{"uri": doc, "version": 2},
		"contentChanges": []any{map[string]any{"text": text, "range": map[string]any{
			"start": map[string]any{"line": line, "character": from},
			"end":   map[string]any{"line": line, "character": to},
		}}},
	}))
	if err != nil {
		t.Fatal(err)
	}
}

// eventually waits for the reparse that follows a pause in the typing.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()

	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(what)
		}
	}
}

// What a function sets in the variables scope is offered in the others, and
// types them, once the typing pauses: not from the next save.
func TestAnEditInAFunctionReachesTheOthers(t *testing.T) {
	const page = "component {\n\tfunction setup() {\n\t\tvar r = new Role();\n\t\tsvc = new Author();\n\t\tvariables.a = r.getRole( 1 );\n\t}\n" +
		"\tfunction other() {\n\t\tsvc.x();\n\t\ta.x();\n\t}\n}"

	s, doc, at := calledWorkspace(t, append([][2]string{{"Page.cfc", page}}, calledFiles...))
	waitForOpenCacheBuild(t, s, doc)

	hover := func(marked string) string {
		out, err := s.handleHover(t.Context(), at(marked))
		if err != nil {
			t.Fatal(err)
		}

		h, _ := out.(*protocol.Hover)

		return hoverText(h)
	}

	if got := hover("|svc.x"); !strings.Contains(got, "Author") {
		t.Fatalf("got %s, want an Author", got)
	}

	typeOver(t, s, doc, 3, 12, 18, "Role")
	eventually(t, "the other function still has an Author", func() bool { return strings.Contains(hover("|svc.x"), "Holds `Role`") })

	// The value may be what another variable of the function's returns.
	typeOver(t, s, doc, 2, 14, 18, "Author")
	eventually(t, "a is not yet a Role", func() bool { return strings.Contains(hover("|a.x"), "Holds `Role`") })

	typeOver(t, s, doc, 4, 12, 13, "total")
	eventually(t, "variables.total is not offered", func() bool {
		names := make([]string, 0, 8)
		for _, it := range s.completionFromCache(doc, 7) {
			names = append(names, it.Label)
		}

		return slices.Contains(names, "total")
	})
}

// Typing an array pauses with its `[` open, which took the functions after it
// for part of the array.
func TestAnOpenBracketKeepsTheOutline(t *testing.T) {
	const page = "component {\n\tfunction one() {\n\t\t\n\t}\n\tfunction two() {\n\t}\n}"

	s, doc, _ := calledWorkspace(t, [][2]string{{"Page.cfc", page}})
	waitForOpenCacheBuild(t, s, doc)

	for _, open := range []string{"var a = [ 'x'", "foo( 'x', "} {
		content, _ := s.getDocument(doc)
		typeOver(t, s, doc, 2, 0, len(strings.Split(content, "\n")[2]), open)

		func() {
			defer s.lockDocOnly(doc)()

			s.reparseOutline(doc)
			s.flushReparse(doc)
		}()

		if scope := s.parseResultOf(doc).FuncScopeAt(4); scope.Name != "two" {
			t.Errorf("%s: line 5 is in %q, want two", open, scope.Name)
		}
	}
}
