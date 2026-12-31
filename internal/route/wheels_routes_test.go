package route

import (
	"slices"
	"strings"
	"testing"
)

func wheelsRoutes(content string) []string {
	routes := ScanWheelsRoutes("config/routes.cfm", content)
	out := make([]string, 0, len(routes))

	for i := range routes {
		r := &routes[i]
		out = append(out, r.Method+" "+r.Pattern+" "+r.Name+" "+r.Handler+"."+r.Action)
	}

	return out
}

// The names, URLs and actions are those Wheels' Mapper.cfc gives.
func TestWheelsRoutesAreDrawnAsWheelsDraws(t *testing.T) {
	for _, c := range []struct{ name, draw, want string }{
		{"a verb", `.get( name = "login", to = "sessions##new" ).post( "authenticate", "login", "sessions##create" )`, `
			GET /login login sessions.new
			POST /login authenticate sessions.create`},
		{"the action is the name", `.get( name = "signUp", controller = "users" )`, `GET /sign-up signUp users.signUp`},
		{"resources", `.resources( "blogPosts" )`, `
			GET /blog-posts blogPosts blogPosts.index
			POST /blog-posts blogPosts blogPosts.create
			GET /blog-posts/new newBlogPost blogPosts.new
			GET /blog-posts/[key]/edit editBlogPost blogPosts.edit
			GET /blog-posts/[key] blogPost blogPosts.show
			PATCH /blog-posts/[key] blogPost blogPosts.update
			PUT /blog-posts/[key] blogPost blogPosts.update
			DELETE /blog-posts/[key] blogPost blogPosts.delete`},
		{"a resource", `.resource( name = "account", only = "show,Edit" )`, `
			GET /account/edit editAccount accounts.edit
			GET /account account accounts.show`},
		{"several", `.resources( name = "cities,news", only = "index,show" )`, `
			GET /cities cities cities.index
			GET /cities/[key] city cities.show
			GET /news newsIndex news.index
			GET /news/[key] news news.show`},
		{"nested, with members", `
			.scope( path = "admin", package = "admin" )
				.resources( name = "users", nested = true, only = "" )
					.resources( name = "permissions", controller = "userpermissions", only = "index,delete" )
					// a member's ( route
					.member()
						.put( "reset" )
					.end()
					.get( name = "search", on = "collection" )
				.end()
			.end()
			.get( name = "after", to = "main##after" )`, `
			GET /admin/users/[userKey]/permissions userPermissions admin.userpermissions.index
			DELETE /admin/users/[userKey]/permissions/[key] userPermission admin.userpermissions.delete
			PUT /admin/users/[key]/reset resetUser admin.users.reset
			GET /admin/users/search searchUsers admin.users.search
			GET /after after main.after`},
		{"blocks", `
			.namespace( "admin" ).get( name = "home", to = "main##index" ).root( to = "main##index" ).end()
			.package( "shop" ).get( name = "cart", to = "carts##show" ).end()
			.controller( "sessions" ).get( name = "out", action = "delete" ).end()
			.api().version( 2 ).resources( name = "users", only = "index" ).end().end()`, `
			GET /admin/home adminHome admin.main.index
			GET /admin adminRoot admin.main.index
			GET /cart shopCart shop.carts.show
			GET /sessions/out sessionsOut sessions.delete
			GET /api/v2/users apiV2Users users.index`},
		{"a callback", `
			.namespace( name = "admin", callback = function( map ) {
				map.resources( name = "users", only = "index", callback = ( map ) => {
					map.get( name = "export", on = "member" );
				} );
			} )
			.get( name = "after", to = "main##after" )`, `
			GET /admin/users adminUsers admin.users.index
			GET /admin/users/[key]/export exportAdminUser admin.users.export
			GET /after after main.after`},
		{"shallow", `
			.resources( name = "posts", nested = true, shallow = true, only = "index" )
				.resources( name = "comments", only = "index,show" )
			.end()`, `
			GET /posts posts posts.index
			GET /posts/[postKey]/comments postComments comments.index
			GET /comments/[key] comment comments.show`},
		{"what cannot be told", `
			.get( name = "x", to = "#where#" ).get( name = "y", to = "[controller]##go" ).get( name = "old", redirect = "/new" )
			.scope( package = pkg ).get( name = "z", to = "a##b" ).end().wildcard()
			.root( method = "get" ).end().end().end().get( name = "still", to = "a##b" )`, `
			GET / root home.index
			GET /still still a.b`},
	} {
		var want []string
		for line := range strings.Lines(c.want) {
			if line = strings.TrimSpace(line); line != "" {
				want = append(want, line)
			}
		}

		if got := wheelsRoutes("<!--- don't ( --->\n<cfscript>\nmapper()" + c.draw + "\n.end();\n</cfscript>"); !slices.Equal(got, want) {
			t.Errorf("%s:\n%s\nwant\n%s", c.name, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
}

// A file being edited is read as far as it goes.
func TestAnUnfinishedRouteFileIsRead(t *testing.T) {
	content := "mapper()\n.resources( name = 'users', nested = true, callback = function( map ) { map.get( name = 'a', to = 'b##c' ); } )\n.scope( 'x' ).end();"
	for i := range len(content) {
		wheelsRoutes(content[:i])
		wheelsRoutes(content[i:])
	}

	routes := ScanWheelsRoutes("routes.cfm", "mapper()\n\n.get( name = 'a',\n to = 'b##c' )\n.get( name = 'd', to = 'b##d' )\n.get( na")
	if len(routes) != 2 || routes[0].Line != 2 || routes[1].Line != 4 {
		t.Errorf("got %+v, want a on line 2 and d on line 4", routes)
	}
}

func TestInflectionsAreWheels(t *testing.T) {
	for pair := range strings.FieldsSeq(`user/users blogPost/blogPosts city/cities key/keys person/people userChild/userChildren
		status/statuses box/boxes match/matches hero/heroes bus/buses index/indices matrix/matrices half/halves wife/wives
		analysis/analyses datum/data news/news mouse/mice octopus/octopi shoe/shoes axis/axes address/addresses`) {
		one, many, _ := strings.Cut(pair, "/")
		if got := Singularize(many); !strings.EqualFold(got, one) {
			t.Errorf("Singularize(%s) = %s, want %s", many, got, one)
		}

		if got := Pluralize(one); !strings.EqualFold(got, many) {
			t.Errorf("Pluralize(%s) = %s, want %s", one, got, many)
		}
	}
}
