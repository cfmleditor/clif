package route

import (
	"slices"
	"strings"
	"testing"
)

func coldBoxRoutes(t *testing.T, body string) []string {
	t.Helper()

	routes := ScanDeclarativeRoutes("config/Router.cfc", "component {\n\tfunction configure(){\n"+body+"\n\t}\n}\n")
	out := make([]string, 0, len(routes))

	for i := range routes {
		r := &routes[i]
		out = append(out, r.Method+" "+r.Pattern+" "+r.Handler+"."+r.Action)
	}

	return out
}

// ColdBox's resources() takes the URL, the id's name and which actions to
// make; only its first argument was read, so every such route was listed under
// a URL that does not exist.
func TestResourcesReadsItsArguments(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want []string
	}{
		"all eight": {`resources( "photos" );`, []string{
			"GET /photos/:id/edit photos.edit", "GET /photos/new photos.new", "GET /photos/:id photos.show",
			"PUT /photos/:id photos.update", "PATCH /photos/:id photos.update", "DELETE /photos/:id photos.delete",
			"GET /photos photos.index", "POST /photos photos.create",
		}},
		"api": {`apiResources( resource = "photos", only = "new,index" );`, []string{"GET /photos photos.index"}},
		"api default": {`apiResources( "photos" );`, []string{
			"GET /photos/:id photos.show", "PUT /photos/:id photos.update", "PATCH /photos/:id photos.update",
			"DELETE /photos/:id photos.delete", "GET /photos photos.index", "POST /photos photos.create",
		}},
		"pattern, id and handler": {
			`resources( resource = "agents", handler = "api.Agents", parameterName = "agentId", pattern = "/sites/:site/agents/", only = [ "show", 'index' ] );`,
			[]string{"GET /sites/:site/agents/:agentId api.Agents.show", "GET /sites/:site/agents api.Agents.index"},
		},
		"by position": {`resources( "photos", "Pics", "pid", "show" );`, []string{"GET /photos/:pid Pics.show"}},
		"through variables": {
			"var except = \"new,edit,create, update,delete\"; var sitePrefix = \"/sites/:site\";\nresources( resource = \"pages\", pattern = \"#siteprefix#/pages\", except = except );",
			[]string{"GET /sites/:site/pages/:id pages.show", "GET /sites/:site/pages pages.index"},
		},
		"a variable with two values": {
			"var p = \"/a\"; if( x ){ p = \"/b\"; }\nresources( resource = \"pages\", pattern = \"#p#/pages\", only = \"index\" );",
			[]string{"GET /#p#/pages pages.index"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := coldBoxRoutes(t, tc.body); !slices.Equal(got, tc.want) {
				t.Errorf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(tc.want, "\n  "))
			}
		})
	}
}

func TestRouteNamesItsHandlerItself(t *testing.T) {
	got := coldBoxRoutes(t, `
		route( "/home", "main.index" );
		route( pattern = "/echo", target = "echo.say", name = "e" );
		route( "/verbs" ).withVerbs( "POST" ).withHandler( "v" ).withAction( "save" );
		route( "/named" ).to( event = "n.go" );`)
	want := []string{"ANY /home main.index", "ANY /echo echo.say", "POST /verbs v.save", "ANY /named n.go"}

	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
