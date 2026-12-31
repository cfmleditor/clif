package route

import (
	"path/filepath"
	"testing"
)

func TestMovedName(t *testing.T) {
	for _, c := range []struct{ name, from, to, want string }{
		{"users", "controllers/Users.cfc", "controllers/Members.cfc", "members"},
		{"Users", "controllers/Users.cfc", "controllers/Members.cfc", "Members"},
		{"Main", "handlers/Main.cfc", "handlers/home.cfc", "home"},
		{"users", "controllers/Users.cfc", "controllers/admin/Users.cfc", "admin.users"},
		{"api.photos", "handlers/api/photos.cfc", "handlers/v1/photos.cfc", "v1.photos"},
		{"api.photos", "handlers/api/photos.cfc", "handlers/api/images.cfc", "api.images"},
		{"admin/users", "controllers/admin/Users.cfc", "controllers/Users.cfc", "users"},
		{"users/show", "views/users/show.cfm", "views/members/show.cfm", "members/show"},
		{"/users/show", "views/users/show.cfm", "views/users/profile.cfm", "/users/profile"},
		{"tweet", "views/users/_tweet.cfm", "views/users/_post.cfm", "post"},

		{"users/tweet", "views/users/_tweet.cfm", "views/members/_tweet.cfm", "members/tweet"},

		{"tweet", "views/users/_tweet.cfm", "views/users/post.cfm", ""},
		{"show", "views/users/show.cfm", "views/members/show.cfm", ""},
		{"people", "controllers/Users.cfc", "controllers/Members.cfc", ""},
		{"users", "controllers/Users.cfc", "other/Users.cfc", ""},
		{"", "controllers/Users.cfc", "controllers/Members.cfc", ""},
	} {
		at := func(p string) string { return filepath.Join(string(filepath.Separator)+"app", filepath.FromSlash(p)) }
		if got := MovedName(c.name, at(c.from), at(c.to)); got != c.want {
			t.Errorf("MovedName(%q, %s, %s) = %q, want %q", c.name, c.from, c.to, got, c.want)
		}
	}
}

// A route that no action answers names its view.
func TestMoveTargetOfAView(t *testing.T) {
	at := func(p string) string { return filepath.Join(string(filepath.Separator)+"app", filepath.FromSlash(p)) }
	view := Target{Kind: KindView, Path: at("views/users/list.cfm")}
	action := Target{Kind: KindController, Method: "list", Path: at("controllers/users.cfc")}
	r := &Resolver{}

	for _, c := range []struct {
		value   string
		targets []Target
		want    string
	}{
		{"users.list", []Target{view}, "people.list"},
		{"admin:users.list", []Target{view}, "admin:people.list"},
		{"users.list", []Target{action, view}, ""},
	} {
		got := ""
		if e, ok := r.MoveTarget(&Ref{Value: c.value}, c.targets, len(c.targets)-1, at("views/people/list.cfm")); ok {
			got = c.value[:e.Start] + e.Text + c.value[e.End:]
		}

		if got != c.want {
			t.Errorf("%s: got %q, want %q", c.value, got, c.want)
		}
	}
}

func TestMoveHandlerKeepsTheURLs(t *testing.T) {
	for _, c := range []struct{ framework, src, moved, want string }{
		{"wheels", `.resources("users")`, "members", `.resources(name="users", controller="members")`},
		{"wheels", `.resources(name="people", controller="users")`, "members", `.resources(name="people", controller="members")`},
		{"wheels", `.get(name="x", to="users##show")`, "members", `.get(name="x", to="members##show")`},
		{"wheels", `.get(name="x", controller="users", action="show")`, "members", `.get(name="x", controller="members", action="show")`},
		{"coldbox", `resources( "users" );`, "members", `resources( resource="users", handler="members" );`},
		{"coldbox", `route( "/users" ).withHandler( "users" ).toAction( "show" );`, "members", `route( "/users" ).withHandler( "members" ).toAction( "show" );`},
		{"coldbox", `route( "/users", "users.show" );`, "members", `route( "/users", "members.show" );`},
	} {
		scan := scannerOf(&DeclarativeRoute{Framework: c.framework})

		drawn := scan("routes", c.src)
		if len(drawn) == 0 {
			t.Errorf("%s draws nothing", c.src)

			continue
		}

		edits, ok := MoveHandler("routes", c.src, &drawn[0], c.moved)
		if got := applyEdits(c.src, edits); !ok || got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.src, got, c.want)
		}
	}

	// Named by the block around it.
	src := `.controller(controller="users").get(name="x", action="show").end()`

	drawn := ScanWheelsRoutes("routes", src)
	if len(drawn) != 1 {
		t.Fatal(drawn)
	}

	if edits, ok := MoveHandler("routes", src, &drawn[0], "members"); ok {
		t.Errorf("changed %v", edits)
	}
}
