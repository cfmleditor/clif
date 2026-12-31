package server

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/config"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// routedApp is an application of a framework on disk, open in a server.
type routedApp struct {
	*Server

	root  string
	files map[string]string
}

func newRoutedApp(t *testing.T, framework string, files map[string]string) *routedApp {
	t.Helper()

	root := t.TempDir()
	s := newTestServer()
	s.workspaceRoots = []string{root}
	s.References, s.clientDocChanges, s.clientRenamesFiles = true, true, true

	for rel, src := range files {
		file := filepath.Join(root, filepath.FromSlash(rel))
		writeTestFile(t, file, src)

		if strings.HasSuffix(rel, ".cfc") {
			s.index.IndexFile(cfpath.ToURI(file), src)
		}
	}

	resolved := config.Resolve(&config.JSON{Frameworks: []string{framework}}, root)
	s.Routes, s.Features = resolved.Routes, resolved.Features

	return &routedApp{Server: s, root: root, files: files}
}

// at opens the file and finds the cursor, `|` in snippet.
func (a *routedApp) at(t *testing.T, rel, snippet string) (uri.URI, protocol.Position) {
	t.Helper()

	docURI := cfpath.ToURI(filepath.Join(a.root, filepath.FromSlash(rel)))
	openDoc(t, a.Server, docURI, a.files[rel])
	line, char := cursorPosition(t, a.files[rel], snippet)

	return docURI, protocol.Position{Line: line, Character: char}
}

// place is a location as file:line:text.
func (a *routedApp) place(t *testing.T, u uri.URI, rng protocol.Range) string {
	t.Helper()

	rel, _ := cfpath.Under(cfpath.FromURI(string(u)), a.root)
	line := strings.Split(a.files[rel], "\n")[rng.Start.Line]

	return fmt.Sprintf("%s:%d:%s", rel, rng.Start.Line+1, line[rng.Start.Character:rng.End.Character])
}

func (a *routedApp) references(t *testing.T, rel, snippet string) []string {
	t.Helper()

	docURI, pos := a.at(t, rel, snippet)

	got, err := a.handleReferences(t.Context(), makeCall(t, protocol.MethodTextDocumentReferences, protocol.ReferenceParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: docURI}, Position: pos,
	}))
	if err != nil {
		t.Fatal(err)
	}

	locs, _ := got.([]protocol.Location)
	out := make([]string, 0, len(locs))

	for i := range locs {
		out = append(out, a.place(t, locs[i].URI, locs[i].Range))
	}

	slices.Sort(out)

	return out
}

// rename is what a rename to renamed changes, or the reason it is refused.
func (a *routedApp) rename(t *testing.T, rel, snippet string) (changed []string, refused string) {
	t.Helper()

	docURI, pos := a.at(t, rel, snippet)

	edit, err := a.performCrossFileRename(docURI, pos, "renamed")
	if err != nil {
		return nil, err.Error()
	}

	for _, change := range edit.DocumentChanges {
		switch c := change.(type) {
		case *protocol.TextDocumentEdit:
			for _, e := range c.Edits {
				if te, ok := e.(*protocol.TextEdit); ok {
					changed = append(changed, a.place(t, c.TextDocument.URI, te.Range))
				}
			}
		case *protocol.RenameFile:
			from, _ := cfpath.Under(cfpath.FromURI(string(c.OldURI)), a.root)
			to, _ := cfpath.Under(cfpath.FromURI(string(c.NewURI)), a.root)
			changed = append(changed, from+" -> "+to)
		}
	}

	slices.Sort(changed)

	return changed, ""
}

func wantList(t *testing.T, what string, got []string, want ...string) {
	t.Helper()

	slices.Sort(want)

	if !slices.Equal(got, want) {
		t.Errorf("%s:\n got %q\nwant %q", what, got, want)
	}
}

func wheelsApp() map[string]string {
	return map[string]string{
		"config/routes.cfm": `<cfscript>
mapper()
	.resources("orders")
	.get(name="register", pattern="register", to="users##signup")
	.get(name="old", pattern="old", controller="users", action="legacy")
	// .get(name="gone", to="users##signup")
.end();
</cfscript>
`,
		"app/controllers/Users.cfc": `component extends="Controller" {
	function config() {
		filters(through="login,audit", only="signup, legacy", type="before");
	}
	function signup() {
		// the user's own: redirectTo(action="signup")
		redirectTo(action="signup");
		flashInsert(error="signup");
	}
	function legacy() {}
	private function login() { redirectTo(controller="orders", action="show"); }
	private function audit() {}
}
`,
		"app/controllers/Orders.cfc":     "component extends=\"Controller\" {\n\tfunction show() {}\n\tfunction signup() { redirectTo(action=\"signup\"); }\n}\n",
		"app/controllers/Controller.cfc": "component extends=\"wheels.Controller\" {}\n",
		"app/views/users/signup.cfm":     "<cfoutput>#linkTo(route=\"register\", text=\"signup\")#</cfoutput>\n",
		"app/views/orders/show.cfm":      "<cfoutput><a href=\"#urlFor(controller='users', action='signup')#\">x</a>#linkTo(controller=\"users\", action=\"legacy\")#</cfoutput>\n",
	}
}

// An action is used by the routes to it and by the lists its controller gives
// the framework, not by its declaration alone.
func TestReferencesToAnActionAreItsRoutes(t *testing.T) {
	a := newRoutedApp(t, "wheels", wheelsApp())

	signup := []string{
		"app/controllers/Users.cfc:3:signup",
		"app/controllers/Users.cfc:7:signup",
		"app/views/orders/show.cfm:1:signup",
		"app/views/users/signup.cfm:1:register",
		"config/routes.cfm:4:signup",
	}

	for file, at := range map[string]string{
		"app/controllers/Users.cfc": "function sig|nup()",
		"app/views/orders/show.cfm": "action='sig|nup'",
		"config/routes.cfm":         "register\", to=\"users##sig|nup",
	} {
		wantList(t, "references from "+file, a.references(t, file, at), signup...)
	}

	wantList(t, "a filter", a.references(t, "app/controllers/Users.cfc", "function log|in()"), "app/controllers/Users.cfc:3:login")
	wantList(t, "drawn by resources", a.references(t, "app/controllers/Orders.cfc", "function sh|ow()"),
		"app/controllers/Users.cfc:11:show", "config/routes.cfm:3:resources")
}

// Renaming an action left every route to it behind, and the application with
// it: the page it was reached by was gone.
func TestRenamingAnActionRenamesItsRoutes(t *testing.T) {
	a := newRoutedApp(t, "wheels", wheelsApp())

	signup := []string{
		"app/controllers/Users.cfc:3:signup",
		"app/controllers/Users.cfc:5:signup",
		"app/controllers/Users.cfc:7:signup",
		"app/views/orders/show.cfm:1:signup",
		"app/views/users/signup.cfm -> app/views/users/renamed.cfm",
		"config/routes.cfm:4:signup",
	}

	for file, at := range map[string]string{
		"app/controllers/Users.cfc": "function sig|nup()",
		"app/views/orders/show.cfm": "action='sig|nup'",
		"config/routes.cfm":         "register\", to=\"users##sig|nup",
	} {
		changed, refused := a.rename(t, file, at)
		if refused != "" {
			t.Errorf("%s: %s", file, refused)
		}

		wantList(t, "rename from "+file, changed, signup...)
	}

	changed, _ := a.rename(t, "app/controllers/Users.cfc", "function leg|acy()")
	wantList(t, "without a view", changed,
		"app/controllers/Users.cfc:3:legacy", "app/controllers/Users.cfc:10:legacy",
		"app/views/orders/show.cfm:1:legacy", "config/routes.cfm:5:legacy")

	changed, _ = a.rename(t, "app/controllers/Users.cfc", "function aud|it()")
	wantList(t, "a filter", changed, "app/controllers/Users.cfc:3:audit", "app/controllers/Users.cfc:12:audit")

	// resources( "orders" ) draws a route to show, and writes no "show": it is
	// drawn beside it.
	changed, refused := a.rename(t, "app/controllers/Orders.cfc", "function sh|ow()")
	if refused != "" {
		t.Error(refused)
	}

	wantList(t, "drawn by resources", changed, "app/controllers/Orders.cfc:2:show", "app/controllers/Users.cfc:11:show",
		"app/views/orders/show.cfm -> app/views/orders/renamed.cfm",
		"config/routes.cfm:3:", "config/routes.cfm:3:", "config/routes.cfm:3:")
}

// An editor that renames no files for a server is told which to rename.
func TestAnEditorThatRenamesNoFilesIsTold(t *testing.T) {
	a := newRoutedApp(t, "wheels", wheelsApp())
	a.clientRenamesFiles = false

	conn := &messageConn{}
	a.conn = conn

	changed, refused := a.rename(t, "app/controllers/Users.cfc", "function sig|nup()")
	if refused != "" || len(changed) != 5 {
		t.Errorf("changed %q, refused %q", changed, refused)
	}

	if want := "Rename the view of 'renamed' yourself: users/signup.cfm to renamed.cfm"; len(conn.messages) != 1 || !strings.HasSuffix(conn.messages[0], want) {
		t.Errorf("sent %q, want %q", conn.messages, want)
	}
}

func TestAColdBoxEventIsAUseOfItsAction(t *testing.T) {
	a := newRoutedApp(t, "coldbox", map[string]string{
		"handlers/Main.cfc": `component {
	this.prehandler_only = "save,edit";
	this.allowedMethods = { save : "POST", "edit" : "save" };
	function index( event ) { relocate( "main.save" ); }
	function save( event ) { relocate( event = "users.save" ); }
	function edit( event ) {}
}
`,
		"handlers/Users.cfc": "component {\n\tfunction save( event ) {}\n\tfunction index( event ) { relocate( \"Main\" ); }\n}\n",
		"views/main/edit.cfm": "<cfoutput>#event.buildLink( \"main.edit\" )# #event.buildLink( \"main.save\" )#" +
			"<!--- #event.buildLink( \"main.save\" )# ---></cfoutput>\n",
	})

	save := []string{
		"handlers/Main.cfc:2:save", "handlers/Main.cfc:3:save", "handlers/Main.cfc:4:save", "views/main/edit.cfm:1:save",
	}

	wantList(t, "references", a.references(t, "handlers/Main.cfc", "function sa|ve("), save...)

	changed, refused := a.rename(t, "handlers/Main.cfc", "function sa|ve(")
	if refused != "" {
		t.Error(refused)
	}

	wantList(t, "rename", changed, append(save, "handlers/Main.cfc:5:save")...)

	for text, want := range map[string]string{
		"component { function configure() { route( \"/x\" ).withHandler( \"main\" ).toAction( \"save\" ); } }":           "",
		"component { function configure() { route( \"/x\" ).toHandler( \"main\" ).withAction( { GET : \"save\" } ); } }": "",
		"component { function configure() { resources( \"main\" );\n route( \"/x\" ).to( \"main.edit\" ); } }":           "",
		"component { function url() { return \"#base#/main/save\"; } }":                                                  "what may be a route to it at Router.cfc:1",
		"component { function run() { x = main.save; /* main.save */ } }":                                                "",
	} {
		a.files["config/Router.cfc"] = text
		writeTestFile(t, filepath.Join(a.root, "config", "Router.cfc"), text)

		if _, refused = a.rename(t, "handlers/Main.cfc", "function sa|ve("); want == "" && refused != "" || !strings.Contains(refused, want) {
			t.Errorf("%s\nrefused %q, want %q", text, refused, want)
		}
	}

	writeTestFile(t, filepath.Join(a.root, "config", "Router.cfc"), "component {}")

	// `Main` alone is main.index, which its text does not say.
	if _, refused = a.rename(t, "handlers/Main.cfc", "function in|dex("); refused != "cannot rename 'index': the route 'Main' goes to it by default at Users.cfc:3" {
		t.Errorf("refused %q", refused)
	}
}

func TestAnFW1ActionIsAUseOfItsMethod(t *testing.T) {
	a := newRoutedApp(t, "fw1", map[string]string{
		"controllers/user.cfc": "component {\n\tfunction list( rc ) {}\n\tfunction save( rc ) { variables.fw.redirect( \"user.list\" ); }\n}\n",
		"views/user/list.cfm":  "<cfoutput><a href=\"#buildURL( '.save' )#\">x</a> #buildURL( 'user.list' )#</cfoutput>\n",
	})

	changed, refused := a.rename(t, "controllers/user.cfc", "function sa|ve(")
	if refused != "" {
		t.Error(refused)
	}

	wantList(t, "without a view", changed, "controllers/user.cfc:3:save", "views/user/list.cfm:1:save")

	changed, refused = a.rename(t, "controllers/user.cfc", "function li|st(")
	if refused != "" {
		t.Error(refused)
	}

	wantList(t, "with its view", changed, "controllers/user.cfc:2:list", "controllers/user.cfc:3:list",
		"views/user/list.cfm -> views/user/renamed.cfm", "views/user/list.cfm:1:list")
}

// Mura's admin is an FW/1 application whose parameter is muraAction, and whose
// actions are of one subsystem unless they name another.
func TestAMuraActionIsOfTheDefaultSubsystem(t *testing.T) {
	const page = `<cfoutput><a href="./?muraAction=cArch.edit&id=#id#">x</a> <a href="./?muraAction=common:cNav.home">y</a></cfoutput>`

	for _, setting := range []string{
		`variables.framework.defaultSubsystem = "core";`,
		`variables.framework = { usingSubsystems = true, defaultSubsystem : 'core', action = "muraAction" };`,
	} {
		a := newRoutedApp(t, "fw1", map[string]string{
			"admin/Application.cfc":             "component { // defaultSubsystem = \"other\"\n" + setting + " }",
			"admin/core/controllers/cArch.cfc":  "component {\n\tfunction edit( rc ) {}\n}\n",
			"admin/common/controllers/cNav.cfc": "component {\n\tfunction home( rc ) {}\n}\n",
			"admin/common/layouts/default.cfm":  page,
			"admin/core/views/carch/edit.cfm":   page,
		})
		a.Routes = config.Resolve(&config.JSON{Frameworks: []string{"fw1", "mura"}}, a.root).Routes

		changed, refused := a.rename(t, "admin/core/controllers/cArch.cfc", "function ed|it(")
		if refused != "" {
			t.Errorf("%s: %s", setting, refused)
		}

		wantList(t, setting, changed, "admin/common/layouts/default.cfm:1:edit", "admin/core/controllers/cArch.cfc:2:edit",
			"admin/core/views/carch/edit.cfm -> admin/core/views/carch/renamed.cfm", "admin/core/views/carch/edit.cfm:1:edit")
	}
}

// to="users##signup" leads to that controller's action: it was looked up as a
// word, and offered every controller that has one.
func TestADrawnRouteLeadsToItsAction(t *testing.T) {
	a := newRoutedApp(t, "wheels", wheelsApp())

	for at, want := range map[string]string{
		"register\", to=\"users##sig|nup":        "app/controllers/Users.cfc:5 app/views/users/signup.cfm:1",
		"controller=\"users\", action=\"leg|acy": "app/controllers/Users.cfc:10",
		"resources(\"ord|ers":                    "app/controllers/Orders.cfc:1",
	} {
		docURI, pos := a.at(t, "config/routes.cfm", at)

		got, err := a.handleDefinition(t.Context(), makeCall(t, protocol.MethodTextDocumentDefinition, protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI}, Position: pos,
		}))
		if err != nil {
			t.Fatal(err)
		}

		locs, _ := got.([]protocol.Location)
		if loc, one := got.(protocol.Location); one {
			locs = []protocol.Location{loc}
		}

		var places []string

		for i := range locs {
			rel, _ := cfpath.Under(cfpath.FromURI(string(locs[i].URI)), a.root)
			places = append(places, fmt.Sprintf("%s:%d", rel, locs[i].Range.Start.Line+1))
		}

		if strings.Join(places, " ") != want {
			t.Errorf("%s leads to %q, want %q", at, places, want)
		}
	}
}

func TestRoutesAreCompletedInTheFilesOwnApplication(t *testing.T) {
	files := map[string]string{}
	for rel, src := range wheelsApp() {
		files["sites/shop/"+rel] = src
	}

	files["app/controllers/Elsewhere.cfc"] = "component {\n\tfunction other() {}\n}\n"

	a := newRoutedApp(t, "wheels", files)
	page := filepath.Join(a.root, "sites", "shop", "app", "views", "users", "signup.cfm")
	controller := filepath.Join(a.root, "sites", "shop", "app", "controllers", "Users.cfc")

	for _, c := range []struct{ file, text, want, not string }{
		{page, "<cfoutput>#linkTo(controller=\"|\")#</cfoutput>", "Users Orders", "Controller"},
		{page, "<cfoutput>#linkTo(controller=\"users\", action=\"|\")#</cfoutput>", "signup legacy", "login audit config show"},
		{page, "<cfoutput>#linkTo(action=\"|\")#</cfoutput>", "signup legacy", "login show"},
		{page, "<form action=\"#urlFor(route='|')#\">", "register orders old", "abs"},
		{controller, "component {\n// the user's\nfunction f() { redirectTo(action=\"|\"); } }", "signup legacy", "login show"},
		{controller, "component { function f() { renderView(template=\"|\"); } }", "signup /orders/show", "users.signup"},
	} {
		before, after, _ := strings.Cut(c.text, "|")
		line, char := cursorAfter(before)

		var labels []string

		for i, items := 0, completeAt(t, a.Server, c.file, before+after, line, char); i < len(items); i++ {
			labels = append(labels, items[i].Label)
		}

		for want := range strings.FieldsSeq(c.want) {
			if !slices.Contains(labels, want) {
				t.Errorf("%s does not offer %s: %.200q", c.text, want, labels)
			}
		}

		for not := range strings.FieldsSeq(c.not) {
			if slices.Contains(labels, not) {
				t.Errorf("%s offers %s", c.text, not)
			}
		}
	}
}
