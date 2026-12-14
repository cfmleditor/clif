package server

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

func resolveCodeAction(t *testing.T, s *Server, a *protocol.CodeAction) protocol.CodeAction {
	t.Helper()

	got, err := s.handleCodeActionResolve(context.Background(), mustJSON(t, a))
	if err != nil {
		t.Fatal(err)
	}

	resolved, ok := got.(protocol.CodeAction)
	if !ok {
		t.Fatalf("resolve answered %#v", got)
	}

	return resolved
}

// A client that resolves edits is sent the refactor actions without them, and
// each resolves to the edit any other client is sent up front: for an
// Application.cfc's events and for an interface's methods alike.
func TestRefactorActionsResolveTheirEditsLazily(t *testing.T) {
	dir := t.TempDir()
	s := newTestServer()
	s.WorkspaceFolders = []string{dir}

	app := uri.File(filepath.Join(dir, "Application.cfc"))
	openDoc(t, s, app, "component {\n\tthis.name = \"x\";\n}\n")

	u := writeCFCs(t, s, dir, map[string]string{
		"IShape.cfc": "interface {\n\tpublic numeric function area();\n\tpublic numeric function perimeter();\n}\n",
		"Square.cfc": "component implements=\"IShape\" {\n}\n",
	})

	cases := []struct {
		name    string
		actions func() []protocol.CodeAction
	}{
		{"lifecycle", func() []protocol.CodeAction { return lifecycleCodeActions(t, s, app) }},
		{"implements", func() []protocol.CodeAction { return refactorActionsAt(t, s, u["Square.cfc"], 0) }},
	}

	for _, c := range cases {
		s.codeActionResolve = false
		eager := c.actions()

		s.codeActionResolve = true
		lazy := c.actions()

		var refactors int

		for i := range eager {
			if eager[i].Edit == nil {
				continue
			}

			refactors++

			l, ok := actionTitled(lazy, eager[i].Title)
			if !ok {
				t.Fatalf("%s: %q is not offered lazily", c.name, eager[i].Title)
			}

			if l.Edit != nil || l.Data == nil {
				t.Fatalf("%s: lazy %q has edit %v and data %s, want only data", c.name, l.Title, l.Edit, l.Data)
			}

			got := resolveCodeAction(t, s, l)
			if !bytes.Equal(mustJSON(t, got.Edit), mustJSON(t, eager[i].Edit)) {
				t.Errorf("%s: %q resolved to %s, want %s", c.name, l.Title, mustJSON(t, got.Edit), mustJSON(t, eager[i].Edit))
			}
		}

		if refactors < 2 {
			t.Errorf("%s: %d refactor actions, want several", c.name, refactors)
		}
	}
}

// An action the text no longer offers, because what it adds was written by
// hand meanwhile, resolves to itself with no edit to apply.
func TestARefactorActionTheTextNoLongerOffersResolvesToNoEdit(t *testing.T) {
	dir := t.TempDir()
	s := newTestServer()
	s.WorkspaceFolders = []string{dir}
	s.codeActionResolve = true

	app := uri.File(filepath.Join(dir, "Application.cfc"))
	openDoc(t, s, app, "component {\n\tthis.name = \"x\";\n}\n")

	one, ok := actionTitled(lifecycleCodeActions(t, s, app), "Add onSessionStart() to Application.cfc")
	if !ok {
		t.Fatal("onSessionStart is not offered")
	}

	s.setDocument(app, "component {\n\tthis.name = \"x\";\n\tfunction onSessionStart() {}\n}\n")

	if got := resolveCodeAction(t, s, one); got.Edit != nil || got.Title != one.Title {
		t.Errorf("resolved to %+v, want the action with no edit", got)
	}

	// An action that was never deferred is answered as it came.
	if got := resolveCodeAction(t, s, &protocol.CodeAction{Title: "x"}); got.Title != "x" || got.Edit != nil {
		t.Errorf("an action with no data resolved to %+v", got)
	}
}

// Only a client that keeps an action's data and resolves its edit is sent
// actions without one, and only it is told the server resolves them.
func TestCodeActionResolveFollowsTheClient(t *testing.T) {
	yes := true
	caps := func(data *bool, props ...string) protocol.ClientCapabilities {
		return protocol.ClientCapabilities{TextDocument: &protocol.TextDocumentClientCapabilities{
			CodeAction: &protocol.CodeActionClientCapabilities{
				DataSupport:    data,
				ResolveSupport: protocol.ClientCodeActionResolveOptions{Properties: props},
			},
		}}
	}

	for _, c := range []struct {
		name string
		caps protocol.ClientCapabilities
		want bool
	}{
		{"no capabilities", protocol.ClientCapabilities{}, false},
		{"resolves edits but drops data", caps(nil, "edit"), false},
		{"keeps data but resolves no edit", caps(&yes, "command"), false},
		{"keeps data and resolves edits", caps(&yes, "edit"), true},
	} {
		if got := clientResolvesCodeActionEdits(c.caps); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}

	s := newTestServer()
	if _, ok := s.capabilities().CodeActionProvider.(protocol.Boolean); !ok {
		t.Errorf("CodeActionProvider %#v for a client that does not resolve, want true", s.capabilities().CodeActionProvider)
	}

	s.codeActionResolve = true

	opts, ok := s.capabilities().CodeActionProvider.(*protocol.CodeActionOptions)
	if !ok || opts.ResolveProvider == nil || !*opts.ResolveProvider {
		t.Errorf("CodeActionProvider %#v, want resolveProvider", s.capabilities().CodeActionProvider)
	}
}
