package server

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/config"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
)

// routeCase is a call, the files its strings link to in order, and what it
// is warned of.
type routeCase struct{ file, call, links, warning string }

func checkRouteCalls(t *testing.T, framework string, files map[string]string, cases []routeCase) {
	t.Helper()

	root := t.TempDir()
	on := true

	s := newTestServer()
	s.workspaceRoots = []string{root}

	for rel, src := range files {
		file := filepath.Join(root, filepath.FromSlash(rel))
		writeTestFile(t, file, src)

		if strings.HasSuffix(rel, ".cfc") {
			s.index.IndexFile(cfpath.ToURI(file), src)
		}
	}

	resolved := config.Resolve(&config.JSON{Frameworks: []string{framework}, Features: &config.Features{RouteDiagnostics: &on}}, root)
	s.Routes, s.Features = resolved.Routes, resolved.Features

	for _, c := range cases {
		page := filepath.Join(root, filepath.FromSlash(c.file))

		src := "component { function go() { " + c.call + "; } }"
		if strings.HasSuffix(c.file, ".cfm") {
			src = "<cfoutput>#" + c.call + "#</cfoutput>"
		}

		var links []string

		for _, link := range s.routeLinks(page, src) {
			rel, _ := cfpath.Under(cfpath.FromURI(string(*link.Target)), root)
			links = append(links, rel)
		}

		if got := strings.Join(links, " "); got != c.links {
			t.Errorf("%s in %s links to %q, want %q", c.call, c.file, got, c.links)
		}

		diags := s.routeDiagnosticsFor(page, src)

		warning := protocol.String("")
		if len(diags) > 0 {
			warning, _ = diags[0].Message.(protocol.String)
		}

		if string(warning) != c.warning || len(diags) > 1 {
			t.Errorf("%s in %s warns %q (%d), want %q", c.call, c.file, warning, len(diags), c.warning)
		}
	}
}

// Wheels names a controller and an action in an argument each, and leaves out
// the controller where it is the file's own: neither was followed, and a
// link's text was reported as a missing route.
func TestAWheelsCallNamesAControllerAndAnAction(t *testing.T) {
	const users, orders = "app/controllers/Users.cfc", "app/controllers/admin/Orders.cfc"

	controller := "component {\n\tfunction index() {}\n\tfunction show() {}\n}\n"

	checkRouteCalls(t, "wheels", map[string]string{
		users:                            controller,
		orders:                           controller,
		"app/views/users/list.cfm":       "x",
		"app/views/users/_row.cfm":       "x",
		"app/views/users/row.cfm":        "x",
		"app/views/users/form/_role.cfm": "x",
		"app/views/shared/_nav.cfm":      "x",
	}, []routeCase{
		{users, `redirectTo( controller = "users", action = "show" )`, users + " " + users, ""},
		{orders, `redirectTo( controller: "users" )`, users, ""},
		{users, `linkTo( text = "Orders.list", controller = "admin/orders", action = "index" )`, orders + " " + orders, ""},
		{users, `urlFor( controller = "admin.Orders", action = "show" )`, orders + " " + orders, ""},
		{users, `redirectTo( action = "index", error = "No such.user" )`, users, ""},
		{orders, `redirectTo( action = "show" )`, orders, ""},
		{"app/views/users/list.cfm", `startFormTag( action = "show" )`, users, ""},
		{"app/views/admin/orders/list.cfm", `buttonTo( action = "index" )`, orders, ""},
		{users, `renderView( action = "list" )`, "app/views/users/list.cfm", ""},
		{users, `renderView( template = "list" )`, "app/views/users/list.cfm", ""},
		{users, `renderView( action = "list", error = "Row could not be saved", success = "row" )`, "app/views/users/list.cfm", ""},
		{orders, `renderView( template = "/users/list" )`, "app/views/users/list.cfm", ""},
		{"app/views/users/list.cfm", `includePartial( "row" )`, "app/views/users/_row.cfm", ""},
		{"app/views/users/list.cfm", `includePartial( "form/role" )`, "app/views/users/form/_role.cfm", ""},
		{orders, `renderPartial( partial = "/shared/nav" )`, "app/views/shared/_nav.cfm", ""},
		// What the controller is may be known only where it runs.
		{users, `redirectTo( controller = params.controller, action = "show" )`, "", ""},
		{users, `redirectTo( controller = "users", action = params.next )`, "", ""},
		{"app/views/shared/_nav.cfm", `linkTo( action = "show" )`, "", ""},
		{"app/controllers/Controller.cfc", `redirectTo( action = "login" )`, "", ""},
		{users, `redirectTo( controller = "users", action = "gone" )`, "", "Route action 'gone' not found on 'controllers.users'."},
		{users, `redirectTo( controller = "gone", action = "show" )`, "", "Route target 'gone/show' does not exist (no handler 'controllers.gone' found)."},
		{orders, `renderPartial( "/shared/gone" )`, "", "View route 'shared/gone' does not exist (expected views/shared/_gone.cfm)."},
	})
}

// FW/1's actions: the default item, a subsystem, the section the file is in,
// and a query string after the action.
func TestAnFW1ActionIsReadAsFW1ReadsIt(t *testing.T) {
	const user, admin, old = "controllers/user.cfc", "subsystems/admin/controllers/main.cfc", "legacy/controllers/main.cfc"

	controller := "component {\n\tfunction default( rc ) {}\n\tfunction save( rc ) {}\n}\n"

	checkRouteCalls(t, "fw1", map[string]string{
		user: controller, admin: controller, old: controller,
		"controllers/main.cfc":                    controller,
		"views/user/list.cfm":                     "x",
		"subsystems/admin/views/main/default.cfm": "x",
	}, []routeCase{
		{user, `redirect( "user.save" )`, user, ""},
		{user, `redirect( "user" )`, user, ""},
		{user, `redirect( "nobody" )`, "", ""},
		{user, `redirect( ".save" )`, user, ""},
		{user, `redirect( "admin:main.save" )`, admin, ""},
		{user, `redirect( "legacy:main.save" )`, old, ""},
		{admin, `redirect( ".save" )`, admin, ""},
		{admin, `redirect( ":user.save" )`, user, ""},
		{user, `redirect( action = "user.save", append = "a.b" )`, user, ""},
		{user, `buildURL( "user.save?id=1" )`, user, ""},
		{user, `buildURL( "user.list" )`, "views/user/list.cfm", ""},
		{user, `redirect( "user.gone" )`, "", "Route action 'gone' not found on 'controllers.user'."},
	})
}
