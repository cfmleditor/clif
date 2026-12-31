package server

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/config"
	cfpath "github.com/cfmleditor/clif/internal/path"
	routepkg "github.com/cfmleditor/clif/internal/route"
)

const wheelsRouteFile = `<cfscript>
mapper()
	.get( name = "login", to = "sessions##new" )
	.post( name = "authenticate", to = "sessions##create" )
	.resources( "users" )
	.namespace( "admin" ).resources( name = "orders", only = "index,show" ).end()
	.get( name = "report", pattern = "report/[id]", to = "users##show" )
	.get( name = "report", pattern = "report", to = "users##index" )
	.get( name = "broken", to = "nobody##index" )
	.root( to = "sessions##new" )
.end();
</cfscript>`

// A route is called by the name config/routes.cfm gives it, and the method the
// call is for says which of the routes that share the name it is.
func TestAWheelsRouteIsFollowedByItsName(t *testing.T) {
	const users, sessions, orders = "app/controllers/Users.cfc", "app/controllers/Sessions.cfc", "app/controllers/admin/Orders.cfc"

	rest := "component {\n\tfunction index() {}\n\tfunction show() {}\n\tfunction new() {}\n\tfunction create() {}\n\tfunction update() {}\n\tfunction delete() {}\n}\n"

	checkRouteCalls(t, "wheels", map[string]string{
		"config/routes.cfm": wheelsRouteFile, users: rest, sessions: rest, orders: rest,
		// Another application of the workspace, with routes of its own.
		"examples/blog/config/routes.cfm":         `<cfscript>mapper().get( name = "login", to = "door##open" ).end();</cfscript>`,
		"examples/blog/app/controllers/Door.cfc":  "component { function open() {} }",
		"examples/blog/app/views/door/open.cfm":   "x",
		"examples/blog/app/views/door/_part.cfm":  "x",
		"app/views/users/show.cfm":                "x",
		"app/views/sessions/authentication/x.cfm": "x",
	}, []routeCase{
		{users, `redirectTo( route = "login" )`, sessions, ""},
		{users, `redirectTo( route = "LOGIN", success = "users.index" )`, sessions, ""},
		{users, `urlFor( "login" )`, sessions, ""},
		{users, `redirectTo( route = "root" )`, sessions, ""},
		{"app/views/users/show.cfm", `linkTo( route = "adminOrder", key = 1, text = "Order" )`, orders, ""},
		{"app/views/users/show.cfm", `buttonTo( route = "authenticate" )`, sessions, ""},
		{"examples/blog/app/views/door/open.cfm", `linkTo( route = "login" )`, "examples/blog/app/controllers/Door.cfc", ""},
		// Two of one name and method, told apart by what the call passes.
		{users, `redirectTo( route = "report" )`, "", ""},
		{users, `redirectTo( route = "nowhere" )`, "", ""},
		{users, `redirectTo( route = "broken" )`, "", ""},
		{users, `redirectTo( route = "users.index" )`, "", ""},
		{users, `redirectTo( route = name )`, "", ""},
	})
}

func TestTheMethodPicksAmongRoutesOfOneName(t *testing.T) {
	root := t.TempDir()
	s := newTestServer()
	s.workspaceRoots = []string{root}

	writeTestFile(t, filepath.Join(root, "config", "routes.cfm"), wheelsRouteFile)

	file := filepath.Join(root, "app", "controllers", "Users.cfc")
	src := "component {\n\tfunction index() {}\n\tfunction show() {}\n\tfunction create() {}\n\tfunction update() {}\n\tfunction delete() {}\n}\n"
	writeTestFile(t, file, src)
	s.index.IndexFile(cfpath.ToURI(file), src)

	s.Routes = config.Resolve(&config.JSON{Frameworks: []string{"wheels"}}, root).Routes
	s.Features.Routes = true

	r := s.routeResolver()
	view := filepath.Join(root, "app", "views", "users", "edit.cfm")

	for call, want := range map[string]string{
		`linkTo( route = "users" )`:                               "index",
		`startFormTag( route = "users" )`:                         "create",
		`linkTo( route = "user", key = 1 )`:                       "show",
		`startFormTag( route = "user", method = "patch" )`:        "update",
		`buttonTo( route = "user", method = "delete" )`:           "delete",
		`startFormTag( route = "user", method = params.method )`:  "show update delete",
		`redirectTo( route = "report" )`:                          "show index",
		`startFormTag( route = "report", method = "definitely" )`: "show index",
	} {
		var got []string

		refs := routepkg.Scan(call, &r.Config)
		for i := range refs {
			for _, target := range r.ResolveFrom(view, &refs[i]) {
				got = append(got, strings.ToLower(target.Method))
			}
		}

		if strings.Join(got, " ") != want {
			t.Errorf("%s goes to %v, want %s", call, got, want)
		}
	}

	// An edit of the route file that is not saved yet counts.
	s.setDocument(cfpath.ToURI(filepath.Join(root, "config", "routes.cfm")), `mapper().get( name = "mine", to = "users##index" ).end();`)

	names := s.enumerateNamedRouteCandidates(r, view)
	if !slices.ContainsFunc(names, func(c routepkg.Candidate) bool { return c.Value == "mine" }) || len(names) != 1 {
		t.Errorf("offers %+v, want the one route of the open file", names)
	}
}

// A call that leaves its controller out is of the one that runs the file. A
// missing action is reported where no controller that can has it.
func TestAnActionOfTheRunningControllerIsReportedMissing(t *testing.T) {
	const (
		users   = "app/controllers/Users.cfc"
		missing = "Route action 'gone' not found on 'controllers.users'."
	)

	files := map[string]string{
		users:                               "component extends=\"Controller\" {\n\tfunction show() {}\n\tfunction save() { renderView( action = \"edit\" ); }\n}\n",
		"app/controllers/Controller.cfc":    "component {\n\tfunction shared() {}\n}\n",
		"app/controllers/Catches.cfc":       "component {\n\tfunction show() {}\n\tfunction onMissingMethod() {}\n}\n",
		"app/controllers/Base.cfc":          "component {}\n",
		"app/controllers/One.cfc":           "component extends=\"Base\" {\n\tfunction login() {}\n}\n",
		"app/controllers/Two.cfc":           "component extends=\"Base\" {}\n",
		"app/controllers/Foreign.cfc":       "component extends=\"lib.Unknown\" {}\n",
		"app/views/users/show.cfm":          `<cfoutput>#includePartial( "form" )#</cfoutput>`,
		"app/views/users/edit.cfm":          "x",
		"app/views/users/orphan.cfm":        `<cfoutput>#includePartial( "loose" )#</cfoutput>`,
		"app/views/users/_form.cfm":         `<cfoutput>#includePartial( "field" )#</cfoutput>`,
		"app/views/users/_field.cfm":        "x",
		"app/views/users/_loose.cfm":        "x",
		"app/views/catches/show.cfm":        "x",
		"app/views/shared/_nav.cfm":         "x",
		"app/views/layout.cfm":              "x",
		"app/views/users/widgets/_deep.cfm": "x",
	}

	checkRouteCalls(t, "wheels", files, []routeCase{
		{users, `redirectTo( action = "gone" )`, "", strings.Replace(missing, ".users", ".Users", 1)},
		{users, `redirectTo( action = "shared" )`, users, ""},
		{users, `includePartial( "gone" )`, "", "View route 'Users/gone' does not exist (expected views/Users/_gone.cfm)."},
		{"app/views/users/show.cfm", `linkTo( action = "gone" )`, "", missing},
		// Shown by an action of another name, and by a view that is.
		{"app/views/users/edit.cfm", `linkTo( action = "gone" )`, "", missing},
		{"app/views/users/_form.cfm", `startFormTag( action = "gone" )`, "", missing},
		{"app/views/users/_field.cfm", `linkTo( action = "gone" )`, "", missing},
		// Nothing says who shows these.
		{"app/views/users/orphan.cfm", `linkTo( action = "gone" )`, "", ""},
		{"app/views/users/_loose.cfm", `linkTo( action = "gone" )`, "", ""},
		{"app/views/users/widgets/_deep.cfm", `linkTo( action = "gone" )`, "", ""},
		{"app/views/shared/_nav.cfm", `linkTo( action = "gone" )`, "", ""},
		{"app/views/layout.cfm", `linkTo( action = "gone" )`, "", ""},
		{"app/views/catches/show.cfm", `linkTo( action = "gone" )`, "", ""},
		{"app/controllers/Foreign.cfc", `redirectTo( action = "gone" )`, "", ""},
		// A base's action may be any subclass's.
		{"app/controllers/Base.cfc", `redirectTo( action = "login" )`, "", ""},
		{"app/controllers/Base.cfc", `redirectTo( action = "gone" )`, "", "Route action 'gone' not found on 'controllers.Base'."},
	})
}

func TestAnFW1SectionsOwnActionIsReportedMissing(t *testing.T) {
	const user, warning = "controllers/user.cfc", "Route action 'gone' not found on 'controllers.user'."

	checkRouteCalls(t, "fw1", map[string]string{
		user:                  "component {\n\tfunction list( rc ) {}\n}\n",
		"views/user/list.cfm": "x", "views/user/_row.cfm": "x",
	}, []routeCase{
		{user, `redirect( ".gone" )`, "", warning},
		{"views/user/list.cfm", `buildURL( ".gone" )`, "", warning},
		{"views/user/_row.cfm", `buildURL( ".gone" )`, "", ""},
	})
}
