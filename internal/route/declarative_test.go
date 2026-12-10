package route

import "testing"

func TestScanDeclarativeRoutes_ColdBoxRouter(t *testing.T) {
	src := `component {
	function configure() {
		route( "/api/users/:id" ).to( "users.show" );
		route( "/login" ).toHandler( "auth" ).toAction( "login" );
		get( "/posts/:id", "posts.show" );
		post( "/posts" ).to( "posts.create" );
		resources( "photos" );
	}
}
`

	routes := ScanDeclarativeRoutes("config/Router.cfc", src)
	if len(routes) < 10 {
		t.Fatalf("expected at least 10 routes (4 explicit + 6 resources), got %d: %+v", len(routes), routes)
	}

	// Match parameterized ColdBox route
	m := MatchDeclarativeRoute(routes, "GET /api/users/42")
	if len(m) != 1 || m[0].Handler != "users" || m[0].Action != "show" {
		t.Fatalf("unexpected match for /api/users/42: %+v", m)
	}

	// Match method-specific POST /posts
	m = MatchDeclarativeRoute(routes, "POST /posts")
	if len(m) != 1 || m[0].Handler != "posts" || m[0].Action != "create" {
		t.Fatalf("unexpected match for POST /posts: %+v", m)
	}

	// Match resources DELETE /photos/99
	m = MatchDeclarativeRoute(routes, "DELETE /photos/99")
	if len(m) != 1 || m[0].Handler != "photos" || m[0].Action != "delete" {
		t.Fatalf("unexpected match for DELETE /photos/99: %+v", m)
	}

	// Match toHandler + toAction
	m = MatchDeclarativeRoute(routes, "/login")
	if len(m) != 1 || m[0].Handler != "auth" || m[0].Action != "login" {
		t.Fatalf("unexpected match for /login: %+v", m)
	}
}

func TestScanDeclarativeRoutes_Taffy(t *testing.T) {
	src := `/**
 * @taffy_uri /users/{id}
 */
component extends="taffy.core.resource" {
	function get(numeric id) {
		return rep({ id: arguments.id });
	}
	function delete(numeric id) {
		return noData();
	}
}
`

	routes := ScanDeclarativeRoutes("resources/user.cfc", src)
	if len(routes) != 2 {
		t.Fatalf("expected 2 Taffy routes, got %d: %+v", len(routes), routes)
	}

	m := MatchDeclarativeRoute(routes, "GET /users/123")
	if len(m) != 1 || m[0].Framework != "taffy" || m[0].Action != "get" {
		t.Fatalf("unexpected Taffy GET match: %+v", m)
	}

	m = MatchDeclarativeRoute(routes, "DELETE /users/123")
	if len(m) != 1 || m[0].Action != "delete" {
		t.Fatalf("unexpected Taffy DELETE match: %+v", m)
	}

	if m := MatchDeclarativeRoute(routes, "POST /users/123"); len(m) != 0 {
		t.Fatalf("expected no Taffy POST match, got %+v", m)
	}
}

func TestScanDeclarativeRoutes_NativeCFMLRest(t *testing.T) {
	src := `component rest="true" restpath="/orders" {
	remote struct function listOrders() httpmethod="GET" {
		return {};
	}

	remote struct function getOrder(required numeric id restargsource="path") httpmethod="GET" restpath="/{id}" {
		return {};
	}
}
`

	routes := ScanDeclarativeRoutes("api/Orders.cfc", src)
	if len(routes) != 2 {
		t.Fatalf("expected 2 native REST routes, got %d: %+v", len(routes), routes)
	}

	m := MatchDeclarativeRoute(routes, "GET /orders")
	if len(m) != 1 || m[0].Framework != "rest" || m[0].Action != "listOrders" {
		t.Fatalf("unexpected REST list match: %+v", m)
	}

	m = MatchDeclarativeRoute(routes, "GET /orders/55")
	if len(m) != 1 || m[0].Action != "getOrder" {
		t.Fatalf("unexpected REST detail match: %+v", m)
	}
}
