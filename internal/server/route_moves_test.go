package server

import (
	"path/filepath"
	"strings"
	"testing"

	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
)

// moveFile is the text the files a move changes have afterwards.
func (a *routedApp) moveFile(t *testing.T, from, to string) map[string]string {
	t.Helper()

	at := func(rel string) string {
		return string(cfpath.ToURI(filepath.Join(a.root, filepath.FromSlash(rel))))
	}

	got, err := a.handleWillRenameFiles(t.Context(), mustMarshal(protocol.RenameFilesParams{
		Files: []protocol.FileRename{{OldURI: at(from), NewURI: at(to)}},
	}))
	if err != nil {
		t.Fatal(err)
	}

	changed := map[string]string{}

	edit, _ := got.(*protocol.WorkspaceEdit)
	if edit == nil {
		return changed
	}

	for _, change := range edit.DocumentChanges {
		c, ok := change.(*protocol.TextDocumentEdit)
		if !ok {
			continue
		}

		edits := make([]protocol.TextEdit, 0, len(c.Edits))

		for _, e := range c.Edits {
			if te, ok := e.(*protocol.TextEdit); ok {
				edits = append(edits, *te)
			}
		}

		rel, _ := cfpath.Under(cfpath.FromURI(string(c.TextDocument.URI)), a.root)
		changed[rel] = applyTextEdits(t, a.files[rel], edits)
	}

	return changed
}

func wantFiles(t *testing.T, got, want map[string]string) {
	t.Helper()

	for rel, text := range want {
		if got[rel] != text {
			t.Errorf("%s:\n got %s\nwant %s", rel, got[rel], text)
		}
	}

	for rel, text := range got {
		if _, ok := want[rel]; !ok {
			t.Errorf("%s changed: %s", rel, text)
		}
	}
}

func movedWheelsApp() map[string]string {
	return map[string]string{
		"config/routes.cfm": `<cfscript>mapper().resources("users").get(name="join", to="users##new").end();</cfscript>`,
		"app/controllers/Users.cfc": `component extends="Controller" { function show() {} function new() {}
			function list() { redirectTo( action = "show" ); renderView( template = "/users/show" ); } }`,
		"app/controllers/Pages.cfc": `component extends="Controller" { function home() { redirectTo( controller = "users", action = "show" ); redirectTo( controller = "users.x" ); } }`,
		"app/views/users/show.cfm":  `#linkTo( route = "join" )#`,
		"app/views/users/new.cfm":   `<cfif cgi.http_referer contains "users.show">x</cfif><!--- users.show --->#users.show#`,
		"app/views/pages/home.cfm":  `#linkTo( controller = "users", action = "new" )##includePartial( "/users/row" )#`,
		"app/views/users/_row.cfm":  `x`,
	}
}

// A framework finds a controller by the name in the route: renamed, every link
// to it was broken.
func TestRenamingAControllerFileChangesItsRoutes(t *testing.T) {
	a := newRoutedApp(t, "wheels", movedWheelsApp())
	conn := &messageConn{}
	a.conn = conn

	wantFiles(t, a.moveFile(t, "app/controllers/Users.cfc", "app/controllers/Members.cfc"), map[string]string{
		"config/routes.cfm":         `<cfscript>mapper().resources(name="users", controller="members").get(name="join", to="members##new").end();</cfscript>`,
		"app/controllers/Pages.cfc": strings.Replace(a.files["app/controllers/Pages.cfc"], `"users", action`, `"members", action`, 1),
		"app/views/pages/home.cfm":  `#linkTo( controller = "members", action = "new" )##includePartial( "/users/row" )#`,
	})

	want := "The views of 'Members' are still in views/users: rename that folder too. " +
		"What may be routes to the old name could not be followed, and is as it was, at users/new.cfm:1."
	if len(conn.messages) != 1 || !strings.HasSuffix(conn.messages[0], want) {
		t.Errorf("said %q, want %q", conn.messages, want)
	}
}

func TestRenamingAViewChangesWhereItIsNamed(t *testing.T) {
	a := newRoutedApp(t, "wheels", movedWheelsApp())

	wantFiles(t, a.moveFile(t, "app/views/users/show.cfm", "app/views/users/profile.cfm"), map[string]string{
		"app/controllers/Users.cfc": strings.Replace(a.files["app/controllers/Users.cfc"], "/users/show", "/users/profile", 1),
	})
	wantFiles(t, a.moveFile(t, "app/views/users", "app/views/members"), map[string]string{
		"app/controllers/Users.cfc": strings.Replace(a.files["app/controllers/Users.cfc"], "/users/show", "/members/show", 1),
		"app/views/pages/home.cfm":  strings.Replace(a.files["app/views/pages/home.cfm"], "/users/row", "/members/row", 1),
	})
}

func TestRenamingAColdBoxHandlerChangesItsEvents(t *testing.T) {
	a := newRoutedApp(t, "coldbox", map[string]string{
		"config/Router.cfc":      `component { function configure() { route( "/x" ).to( "api.users.show" ); resources( resource = "api.users" ); } }`,
		"handlers/api/users.cfc": `component { function index() {} function show( event ) { event.setView( "main/index" ); } }`,
		"handlers/main.cfc":      `component { function index( event ) { relocate( "api.users.show" ); runEvent( event = "api.users.index" ); } }`,
		"views/main/index.cfm":   `<a href="#event.buildLink( 'api.users.show' )#">x</a><input type="hidden" name="event" value="api.users.show">`,
	})

	wantFiles(t, a.moveFile(t, "handlers/api", "handlers/v1"), map[string]string{
		"config/Router.cfc":    `component { function configure() { route( "/x" ).to( "v1.users.show" ); resources( resource = "api.users", handler="v1.users" ); } }`,
		"handlers/main.cfc":    strings.ReplaceAll(a.files["handlers/main.cfc"], "api.", "v1."),
		"views/main/index.cfm": strings.ReplaceAll(a.files["views/main/index.cfm"], "api.", "v1."),
	})
}

// An action is called by no code: the lens and the callers counted none.
func TestRoutesCountAsUsesOfAnAction(t *testing.T) {
	a := newRoutedApp(t, "wheels", movedWheelsApp())
	docURI, _ := a.at(t, "app/controllers/Users.cfc", "function sh|ow()")

	// The second answer is from what the first kept.
	for range 2 {
		got, err := a.handleCodeLens(t.Context(), mustMarshal(protocol.CodeLensParams{TextDocument: protocol.TextDocumentIdentifier{URI: docURI}}))
		if err != nil {
			t.Fatal(err)
		}

		lenses, _ := got.([]protocol.CodeLens)
		titles := make([]string, 0, len(lenses))

		for i := range lenses {
			titles = append(titles, lenses[i].Command.Title)
		}

		// show: resources(), its own redirectTo() and renderView(), and that of
		// Pages. new: resources(),
		// to=, the route's name and linkTo().
		if want := "4 usages, 4 usages"; strings.Join(titles, ", ") != want {
			t.Errorf("lenses %q, want %q", titles, want)
		}
	}

	got, err := a.handleCallHierarchyIncomingCalls(t.Context(), mustMarshal(protocol.CallHierarchyIncomingCallsParams{
		Item: protocol.CallHierarchyItem{Name: "show", URI: docURI, Kind: protocol.SymbolKindFunction},
	}))
	if err != nil {
		t.Fatal(err)
	}

	calls, _ := got.([]protocol.CallHierarchyIncomingCall)
	names := make([]string, 0, len(calls))

	for i := range calls {
		names = append(names, calls[i].From.Name)
	}

	if want := "home list routes.cfm"; strings.Join(names, " ") != want {
		t.Errorf("callers %q, want %q", names, want)
	}

	found, err := a.cmdFindRefs(t.Context(), []protocol.LSPAny{mustMarshal("show"), mustMarshal(string(docURI))})
	if err != nil {
		t.Fatal(err)
	}

	if out, _ := found.(string); strings.Count(out, "show") < 3 || !strings.Contains(out, "4 match(es)") {
		t.Errorf("found %s", out)
	}
}
