package route

import (
	"testing"
)

func TestColdBoxToActionOffsetSkipsParamNameAndComments(t *testing.T) {
	t.Parallel()

	src := `component {
	function configure() {
		route("/a").withHandler("users").toAction( action = "act" );
		route("/b").withHandler("users").toAction( /* show */ "show" );
		get("/c").withHandler("users").toAction("detail");
		post("/d", "users.create");
	}
}`

	routes := ScanDeclarativeRoutes("config/Router.cfc", src)
	if len(routes) != 4 {
		t.Fatalf("expected 4 routes, got %d: %+v", len(routes), routes)
	}

	for _, r := range routes {
		if r.Start == 0 || r.End <= r.Start {
			t.Errorf("route %+v has invalid Start/End (%d..%d)", r, r.Start, r.End)
		}

		if r.ActionAt <= 0 || r.ActionAt+len(r.Action) > len(src) {
			t.Fatalf("route %+v has invalid ActionAt %d", r, r.ActionAt)
		}

		got := src[r.ActionAt : r.ActionAt+len(r.Action)]
		if got != r.Action {
			t.Errorf("route %s: src[ActionAt:] = %q, want %q", r.Pattern, got, r.Action)
		}

		// Must be immediately preceded by a quote or dot (never part of `action =` or a comment).
		prev := src[r.ActionAt-1]
		if prev != '"' && prev != '\'' && prev != '.' {
			t.Errorf("route %s: ActionAt points outside string literal (preceded by %q in %q)", r.Pattern, prev, src[r.ActionAt-4:r.ActionAt+len(r.Action)+2])
		}
	}
}

func TestLayoutStringsSkipsCommentsAndStrings(t *testing.T) {
	t.Parallel()

	src := `component {
	function f() {
		// event.setLayout("Main")
		/* event.setLayout("Main") */
		var msg = 'event.setLayout("Main")';
		event.setLayout("Real");
	}
}`

	var found []string

	layoutStrings(src, func(start, end int, _ string, _ bool) {
		if end > start {
			found = append(found, src[start:end])
		}
	})

	if len(found) != 1 || found[0] != `"Real"` {
		t.Fatalf("expected only %q, got %v", `"Real"`, found)
	}
}

func TestMoveHandlerSkipsMultiPositionalResources(t *testing.T) {
	t.Parallel()

	src := `<cfscript>
mapper()
	.resources("users", false)
.end();
</cfscript>`

	routes := ScanWheelsRoutes("config/routes.cfm", src)
	if len(routes) == 0 {
		t.Fatal("expected scanned Wheels resource routes")
	}

	if edits, ok := MoveHandler("config/routes.cfm", src, &routes[0], "accounts"); ok && len(edits) > 0 {
		t.Fatalf("expected MoveHandler to refuse multi-positional .resources(\"users\", false), got edits %+v", edits)
	}
}

func TestResolverInGuardsNilLookups(t *testing.T) {
	t.Parallel()

	r := &Resolver{}
	sub := r.in("/app/sub", "/app")

	if sub.Lookups.ComponentPath != nil || sub.Lookups.DirExists != nil || sub.Lookups.FindFile != nil {
		t.Fatalf("expected nil lookups to stay nil in Resolver.in, got %+v", sub.Lookups)
	}
}
