package server

import (
	"context"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/config"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
)

func setupColdBoxRouteServer(t *testing.T, routeDiag bool) (*Server, string) {
	t.Helper()

	root := t.TempDir()
	for _, rel := range []string{"handlers", "views/users", "config"} {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(rel)), 0o750); err != nil {
			t.Fatal(err)
		}
	}

	write := func(rel, content string) string {
		t.Helper()

		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		return p
	}

	usersHandler := write("handlers/users.cfc", `component {
	function preHandler(event, rc, prc) {}
	function index(event, rc, prc) {}
	function show(event, rc, prc) {}
}
`)
	dynamicHandler := write("handlers/dynamic.cfc", `component {
	function onMissingAction(missingAction, event, rc, prc) {}
}
`)
	write("views/users/index.cfm", "<cfoutput>index</cfoutput>")
	write("views/users/list.cfm", "<cfoutput>list</cfoutput>")
	write("config/Router.cfc", `component {
	function configure() {
		route("/users/:id").to("users.show").as("users.profile");
	}
}
`)

	s := newTestServer()
	s.workspaceRoots = []string{root}

	resolved := config.Resolve(&config.JSON{
		Frameworks: []string{"coldbox"},
		Features:   &config.Features{RouteDiagnostics: &routeDiag},
	}, root)

	s.Routes = resolved.Routes
	s.Features = resolved.Features

	s.index.IndexFile(cfpath.ToURI(usersHandler), mustReadFile(t, usersHandler))
	s.index.IndexFile(cfpath.ToURI(dynamicHandler), mustReadFile(t, dynamicHandler))

	return s, root
}

func mustReadFile(t *testing.T, path string) string {
	t.Helper()

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return string(b)
}

func completeAt(t *testing.T, s *Server, docPath, content string, line, char uint32) []protocol.CompletionItem {
	t.Helper()

	u := cfpath.ToURI(docPath)
	s.setDocument(u, content)

	raw, err := json.Marshal(protocol.CompletionParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: u},
		Position:     protocol.Position{Line: line, Character: char},
	})
	if err != nil {
		t.Fatal(err)
	}

	res, err := s.handleCompletion(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}

	list, ok := res.(*protocol.CompletionList)
	if !ok {
		t.Fatalf("unexpected completion response type %T", res)
	}

	return list.Items
}

func routeCompletionByLabel(items []protocol.CompletionItem) map[string]protocol.CompletionItem {
	out := make(map[string]protocol.CompletionItem, len(items))
	for i := range items {
		out[items[i].Label] = items[i]
	}

	return out
}

func TestRouteCompletion_ColdBoxViewsActionsAndNamedRoutes(t *testing.T) {
	s, root := setupColdBoxRouteServer(t, false)
	page := filepath.Join(root, "handlers", "main.cfc")

	// 1. View completion inside event.setView("users/|")
	viewSrc := "component {\n\tfunction go() {\n\t\tevent.setView(\"users/\");\n\t}\n}\n"
	items := routeCompletionByLabel(completeAt(t, s, page, viewSrc, 2, 23))

	it, ok := items["users/list"]
	if !ok {
		t.Fatalf("expected users/list in view completions, got %v", items)
	}

	if _, ok := items["users/index"]; !ok {
		t.Errorf("expected users/index in view completions, got %v", items)
	}

	te, ok := it.TextEdit.(*protocol.TextEdit)
	if !ok || te.Range.Start.Character != 17 || te.NewText != "users/list" {
		t.Errorf("unexpected TextEdit for users/list: %+v", it.TextEdit)
	}

	// 2. Action & named-route completion inside relocate("users.|")
	actionSrc := "component {\n\tfunction go() {\n\t\trelocate(\"users.\");\n\t}\n}\n"
	actionItems := routeCompletionByLabel(completeAt(t, s, page, actionSrc, 2, 18))

	for _, want := range []string{"users.index", "users.show", "users.profile"} {
		if _, ok := actionItems[want]; !ok {
			t.Errorf("expected %q in relocate completions, got %v", want, actionItems)
		}
	}

	if _, bad := actionItems["users.preHandler"]; bad {
		t.Error("lifecycle method preHandler should not appear in route completions")
	}

	// 3. Query-param completion inside href="index.cfm?event=users.|"
	linkSrc := `<a href="index.cfm?event=users.">Users</a>`
	queryItems := routeCompletionByLabel(completeAt(t, s, filepath.Join(root, "views", "nav.cfm"), linkSrc, 0, 31))

	if _, ok := queryItems["users.show"]; !ok {
		t.Errorf("expected users.show in event= query completions, got %v", queryItems)
	}
}

func TestRouteCompletion_WheelsControllerAndActionNamedArgs(t *testing.T) {
	root := t.TempDir()
	ctrlDir := filepath.Join(root, "controllers")

	if err := os.MkdirAll(ctrlDir, 0o750); err != nil {
		t.Fatal(err)
	}

	usersCtrl := filepath.Join(ctrlDir, "users.cfc")
	ctrlSrc := `component {
	function config() {}
	function index() {}
	function edit() {}
}
`

	if err := os.WriteFile(usersCtrl, []byte(ctrlSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	s := newTestServer()
	s.workspaceRoots = []string{root}
	resolved := config.Resolve(&config.JSON{Frameworks: []string{"wheels"}}, root)
	s.Routes = resolved.Routes
	s.Features = resolved.Features
	s.index.IndexFile(cfpath.ToURI(usersCtrl), ctrlSrc)

	viewFile := filepath.Join(root, "views", "home.cfm")

	// controller="|"
	ctrlCall := `#linkTo(controller="")#`
	ctrlItems := routeCompletionByLabel(completeAt(t, s, viewFile, ctrlCall, 0, 20))

	if _, ok := ctrlItems["users"]; !ok {
		t.Fatalf("expected controller 'users', got %v", ctrlItems)
	}

	// controller="users", action="|"
	actCall := `#linkTo(controller="users", action="")#`
	actItems := routeCompletionByLabel(completeAt(t, s, viewFile, actCall, 0, 36))

	for _, want := range []string{"index", "edit"} {
		if _, ok := actItems[want]; !ok {
			t.Errorf("expected action %q for controller=users, got %v", want, actItems)
		}
	}

	if _, bad := actItems["config"]; bad {
		t.Error("lifecycle method config() should not appear in action completions")
	}
}

func TestRouteDiagnosticsAndQuickFixes(t *testing.T) {
	s, root := setupColdBoxRouteServer(t, true)
	docPath := filepath.Join(root, "handlers", "main.cfc")
	docURI := cfpath.ToURI(docPath)

	src := `component {
	function go(event, rc, prc) {
		event.setView("users/list");
		event.setView("users/lst");
		relocate("users.show");
		relocate("users.shw");
		relocate("users.profile");
		relocate("admin:users.missing");
		event.setView("users/#rc.view#");
		relocate("dynamic.anything");
	}
}
`
	s.setDocument(docURI, src)

	diags := s.routeDiagnosticsFor("", src)
	if len(diags) != 2 {
		t.Fatalf("expected 2 route diagnostics (users/lst and users.shw), got %d: %+v", len(diags), diags)
	}

	var viewDiag, actionDiag *protocol.Diagnostic

	for i := range diags {
		d := &diags[i]
		if diagCodeString(d.Code) != routeDiagCode {
			t.Errorf("unexpected diag code %v", d.Code)
		}

		msg := diagCodeString(d.Message)
		if strings.Contains(msg, "users/lst") {
			viewDiag = d
		} else if strings.Contains(msg, "shw") {
			actionDiag = d
		}
	}

	if viewDiag == nil || actionDiag == nil {
		t.Fatalf("missing expected diagnostics in %+v", diags)
	}

	// Quick fix 1: create missing view file.
	viewFixes := s.quickFixActions(docURI, src, []protocol.Diagnostic{*viewDiag})
	if len(viewFixes) != 1 || !strings.Contains(viewFixes[0].Title, "views/users/lst.cfm") {
		t.Fatalf("unexpected view quick fixes: %+v", viewFixes)
	}

	if viewFixes[0].Edit == nil || len(viewFixes[0].Edit.DocumentChanges) != 2 {
		t.Fatalf("expected CreateFile + TextDocumentEdit in view quick fix, got %+v", viewFixes[0].Edit)
	}

	// Quick fix 2: add missing action method to handlers/users.cfc.
	actionFixes := s.quickFixActions(docURI, src, []protocol.Diagnostic{*actionDiag})
	if len(actionFixes) != 1 || !strings.Contains(actionFixes[0].Title, "Add action 'shw'") {
		t.Fatalf("unexpected action quick fixes: %+v", actionFixes)
	}

	usersURI := cfpath.ToURI(filepath.Join(root, "handlers", "users.cfc"))
	if actionFixes[0].Edit == nil || len(actionFixes[0].Edit.Changes[usersURI]) != 1 {
		t.Fatalf("expected TextEdit targeting users.cfc, got %+v", actionFixes[0].Edit)
	}

	if inserted := actionFixes[0].Edit.Changes[usersURI][0].NewText; !strings.Contains(inserted, "function shw( event, rc, prc )") {
		t.Errorf("unexpected action stub: %q", inserted)
	}

	// Feature switch off produces 0 diagnostics.
	sOff, _ := setupColdBoxRouteServer(t, false)
	if got := sOff.routeDiagnosticsFor("", src); len(got) != 0 {
		t.Errorf("expected 0 diagnostics with routeDiagnostics=false, got %+v", got)
	}
}
