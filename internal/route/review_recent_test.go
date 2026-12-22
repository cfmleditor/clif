package route

import (
	"strings"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/testutil"
)

func routeList(t *testing.T, path, src string) string {
	t.Helper()

	var out []string

	routes := ScanDeclarativeRoutes(path, src)
	for i := range routes {
		r := &routes[i]
		out = append(out, r.Method+" "+r.Pattern+" "+r.Handler+"."+r.Action)
	}

	return strings.Join(out, "; ")
}

func TestReviewDeclarativeScanners(t *testing.T) {
	for name, tc := range map[string]struct{ path, src, want string }{
		"apostrophe in a comment": {
			"config/Router.cfc",
			"component { function configure() {\n get(\"/users/:id\", // the user's profile\n \"users.show\");\n /* it's */ post(\"/users\", \"users.create\");\n} }",
			"GET /users/:id users.show; POST /users users.create",
		},
		"capitalised .To(": {
			"modules/x/Config.cfc",
			`component { function configure() { route("/a").To("a.index"); } }`,
			"ANY /a a.index",
		},
		"taffy colon form": {
			"resources/user.cfc",
			`component taffy:uri="/users/{id}" { function get() {} }`,
			"GET /users/{id} .get",
		},
		"struct default before httpmethod": {
			"api/O.cfc",
			`component rest="true" restpath="/o" {
 remote any function list(struct opts = {}) httpmethod="GET" restpath="/items" {} }`,
			"GET /o/items .list",
		},
		"attribute named inside a value": {
			"api/O.cfc",
			`component rest="true" restpath="/o" {
 remote any function add() hint="sets httpmethod=POST" httpmethod="GET" restpath="/i" {} }`,
			"GET /o/i .add",
		},
	} {
		if got := routeList(t, tc.path, tc.src); !strings.EqualFold(got, tc.want) {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// A call that is no route is not read to its end, however deeply they nest.
func TestReviewNestedCallsInARouterScaleLinearly(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping scaling check under -short")
	}

	cost := func(n int) time.Duration {
		src := "component { function configure() { " + strings.Repeat("a(", n) + strings.Repeat(")", n) + "; } }"
		start, rounds := time.Now(), 0

		for time.Since(start) < 200*time.Millisecond {
			ScanDeclarativeRoutes("config/Router.cfc", src)

			rounds++
		}

		return time.Since(start) / time.Duration(rounds)
	}

	testutil.AssertCostRatio(t, "8x the nesting", 24, func() (small, large float64) {
		return float64(cost(2000)), float64(cost(16000))
	})
}
