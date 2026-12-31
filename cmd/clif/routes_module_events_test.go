package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// `clif routes` reads files as it needs them, so nothing had told it which
// modules the workspace has.
func TestRoutesFollowsTheEventsOfAModule(t *testing.T) {
	root := t.TempDir()
	handler := `component { function save( event, rc, prc ) {} function index( event, rc, prc ) {} }`

	for rel, src := range map[string]string{
		".clif.json":                             `{"workspaceName":"shop","frameworks":["coldbox"]}`,
		"handlers/Main.cfc":                      `component { function index( event, rc, prc ) { relocate( "shop:api.Cart.save" ); relocate( "shop:api.Gone.save" ); } }`,
		"config/Router.cfc":                      `component { function configure() { route( "/cart" ).to( "store:api.Cart.save" ); } }`,
		"modules_app/shop/ModuleConfig.cfc":      `component { this.aliases = "store"; function configure() {} }`,
		"modules_app/shop/handlers/api/Cart.cfc": handler,
	} {
		writeTestFile(t, filepath.Join(root, filepath.FromSlash(rel)), src)
	}

	res := scanRoutes([]string{root}, true)

	var got []string
	for _, f := range res.resolved {
		got = append(got, f.Route+" -> "+strings.Join(f.Targets, " "))
	}

	want := "shop:api.Cart.save -> modules_app.shop.handlers.api.cart.save()"
	if joined := strings.Join(got, "\n"); !strings.Contains(joined, want) {
		t.Errorf("resolved:\n%s\nwant %s", joined, want)
	}

	if len(res.unresolved) != 1 || res.unresolved[0].Route != "shop:api.Gone.save" {
		t.Errorf("unresolved: %+v", res.unresolved)
	}

	if len(res.declarative) != 1 || !strings.Contains(filepath.ToSlash(res.declarative[0].Target), "modules_app/shop/handlers/api/Cart.cfc") {
		t.Errorf("the router's: %+v", res.declarative)
	}
}
