package main

import (
	"path/filepath"
	"testing"
)

// An action the handler inherits resolves.
func TestReviewDeclarativeRouteInheritedAction(t *testing.T) {
	dir := t.TempDir()

	writeTestFile(t, filepath.Join(dir, "config", "Router.cfc"), `component {
	function configure() { route("/api/users/:id").to("users.show").get(); }
}
`)
	writeTestFile(t, filepath.Join(dir, "handlers", "Base.cfc"), `component { function show(event) {} }`)
	writeTestFile(t, filepath.Join(dir, "handlers", "users.cfc"), `component extends="Base" {}`)

	res := scanRoutes([]string{dir}, true)
	if len(res.declarative) != 1 {
		t.Fatalf("routes: %+v", res.declarative)
	}

	if d := res.declarative[0]; !d.Resolved || d.Target != "handlers/users.cfc#show()" {
		t.Errorf("%+v", d)
	}
}
