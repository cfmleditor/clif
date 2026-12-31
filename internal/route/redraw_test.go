package route

import (
	"strings"
	"testing"
)

func TestRedrawKeepsEveryRouteButTheAction(t *testing.T) {
	const tab = "\n\t"

	for _, c := range []struct{ framework, action, src, want string }{
		{
			"wheels", "show", tab + `.resources("users")` + tab + `.end();`,
			tab + `.resources(name="users", except="show")` + tab + `.get(name="user", pattern="users/[key](.[format])", to="users##renamed")` + tab + `.end();`,
		},
		{
			"wheels", "update", tab + `.resources(name="users", only="edit,update")`,
			tab + `.resources(name="users", only="edit")` + tab + `.patch(name="user", pattern="users/[key](.[format])", to="users##renamed")` +
				tab + `.put(name="user", pattern="users/[key](.[format])", to="users##renamed")`,
		},
		{
			"wheels", "index", tab + `.namespace("admin")` + tab + `.resources(name="users", only="index")`,
			tab + `.namespace("admin")` + tab + `.resources(name="users", only="index", except="index")` + "#",
		},
		{"wheels", "show", tab + `.resources(name="users", nested=true)` + tab + tab + `.resources("tweets")` + tab + `.end()`, "*"},
		{"wheels", "show", tab + `.resources(name="tweets", nested=true, constraints={key="\d+"}).get(name="find", on="collection")` + tab + `.end().resources("logs")`, "*"},
		{"wheels", "show", `mapper().resources(name="tweets", callback=function(map) { map.resources("users"); }).end();`, "*"},
		{
			"wheels", "new", tab + `.resources("users")`,
			tab + `.get(name="newUser", pattern="users/new(.[format])", to="users##renamed")` + tab + `.resources(name="users", except="new")`,
		},
		{"wheels", "about", tab + `.get(name="about", controller="site")`, tab + `.get(action="renamed", name="about", controller="site")`},
		{"wheels", "index", tab + `.root()`, tab + `.root(to="home##renamed")`},

		// It cannot be told: a list of resources, a constraint on the last
		// route, a block not closed, a call by position.
		{"wheels", "show", tab + `.resources("users,tweets")`, ""},
		{"wheels", "show", tab + `.resources("users").whereNumber("key")`, ""},
		{"wheels", "show", tab + `.resources(name="users", nested=true)`, ""},
		{"wheels", "show", tab + `.resources("users", true).end()`, ""},
		{"wheels", "about", tab + `.controller("site").get("about")`, ""},

		{"coldbox", "show", tab + `resources( "photos" );`, tab + `resources( resource="photos", except="show,update,delete" )` + tab +
			"\t" + `.route( "/photos/:id" )` + tab + "\t" + `.as( "photos.process" )` + tab + "\t" + `.withHandler( "photos" )` + tab + "\t" +
			`.toAction( { GET : "renamed", PUT : "update", PATCH : "update", DELETE : "delete" } );`},
		{"coldbox", "index", tab + `apiResources( resource = "photos", handler = "api.photos" );`, "*"},
		{"coldbox", "new", tab + `resources( resource = "photos", only = [ "new", "show" ] );`, tab + `route( "/photos/new" )` + tab + "\t" +
			`.as( "photos.new" )` + tab + "\t" + `.withHandler( "photos" )` + tab + "\t" + `.toAction( { GET : "renamed" } )` + tab + "\t" +
			`.resources( resource = "photos", only = "show" );`},
		{"coldbox", "show", tab + `resources( resource = "photos", module = "shop" );`, ""},
		{"coldbox", "show", tab + `resources( resource = "photos", except = notThese );`, ""},
		{"coldbox", "show", tab + `resources( resource = "photos", only = [ "show", other ] );`, ""},
	} {
		scan := ScanWheelsRoutes
		if c.framework == "coldbox" {
			scan = scanColdBoxRouter
		}

		drawn := scan("routes", c.src)
		if len(drawn) == 0 {
			t.Errorf("%s draws nothing", c.src)

			continue
		}

		for i := range drawn {
			dr := &drawn[i]
			if dr.Action != c.action {
				continue
			}

			edits, ok := Redraw("routes", c.src, dr, "renamed")
			if ok != (c.want != "") {
				t.Errorf("%s: %v, want %q", c.src, edits, c.want)

				break
			}

			if !ok {
				break
			}

			got := applyEdits(c.src, edits)
			t.Logf("%s\n=>%s", c.src, got)

			if c.want != "*" && got != c.want && !strings.HasSuffix(c.want, "#") {
				t.Errorf("%s:\n got %s\nwant %s", c.src, got, c.want)
			}
		}
	}
}

// A route chained after another is one of its own: it was read as part of the
// first, which then led where the last did.
func TestAColdBoxRouteChainedAfterAnother(t *testing.T) {
	drawn := scanColdBoxRouter("Router.cfc", `route( "/a" ).to( "main.a" )
	.route( "/b" ).withHandler( "main" ).toAction( { GET : "b", POST : "save" } ).resources( resource = "photos", only = "index" );
	event.route( "main.a" );`)

	got := make([]string, 0, len(drawn))
	for i := range drawn {
		got = append(got, drawn[i].Method+" "+drawn[i].Pattern+" "+drawn[i].Handler+"."+drawn[i].Action)
	}

	if want := "ANY /a main.a, GET /b main.b, POST /b main.save, GET /photos photos.index"; strings.Join(got, ", ") != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// A route file is edited while it is asked about.
func TestRedrawAndFieldsReadUnfinishedFiles(t *testing.T) {
	for _, src := range []string{
		`mapper().scope(path="x").resources(name="users", only="show", nested=true).get(name="a", on="member").end().root().end();`,
		`component { function configure() { resources( "photos" ); route( "/x" ).withAction( { "GET" : "show", post = 'x' } ).toHandler( "y" ); } }`,
		`<input type="hidden" name="event" value="a.b"> x.event.value = 'c.d';`,
	} {
		for end := range len(src) + 1 {
			text := src[:end]
			Scan(text, &Config{QueryParams: []string{"event"}})

			for _, scan := range []func(string, string) []DeclarativeRoute{ScanWheelsRoutes, scanColdBoxRouter} {
				drawn := scan("routes", text)
				for i := range drawn {
					Redraw("routes", text, &drawn[i], "renamed")

					if at := drawn[i].ActionAt; at > 0 && !strings.EqualFold(text[at:at+len(drawn[i].Action)], drawn[i].Action) {
						t.Fatalf("%s: action at %d", text, at)
					}
				}
			}
		}
	}
}

func TestAFormsFieldIsARoute(t *testing.T) {
	const page = `<input type="hidden" name="event" value="main.save">
<input value='users.edit' type=hidden
	name = 'event'/> <button name="event" value="main.go">x</button>
<script>form.event.value = 'main.find'; if (form.event.value == 'main.not') {}</script>
<input name="event" value="save"> <input name="event" value="#rc.event#"> <input name="event"><input value="main.other">
<script>$.post( u, { event : 'main.sent', 'event': "main.also", o: x.event } ); $.get( u, "event=main.got&id=" + id );</script>
<cfparam name="event" value="main.param"> <input name="events" value="main.more">`

	refs := Scan(page, &Config{QueryParams: []string{"event"}})
	got := make([]string, 0, len(refs))

	for i := range refs {
		got = append(got, refs[i].Value)
	}

	if want := "main.save users.edit main.go main.find main.sent main.also main.got"; strings.Join(got, " ") != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
