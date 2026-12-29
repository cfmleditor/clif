package main

import (
	"path/filepath"
	"testing"
)

// A module's router names the module's own handlers. The one of that name in
// another module answered instead, and only when a lookup happened to have
// read it, so the same command gave two reports.
func TestAModulesRouterNamesItsOwnHandlers(t *testing.T) {
	dir := t.TempDir()

	const handler = "component { function index( event ){} }"

	for name, src := range map[string]string{
		".clif.json":                             `{"workspaceName":"t"}`,
		"config/Router.cfc":                      `component { function configure(){ route( "/", "main.index" ); route( "/m", "Entry.index" ); } }`,
		"handlers/main.cfc":                      handler,
		"models/Entry.cfc":                       handler,
		"modules/admin/handlers/entries.cfc":     handler,
		"modules/api/config/Router.cfc":          `component { function configure(){ resources( resource = "entries", only = "index" ); resources( resource = "gone", only = "index" ); } }`,
		"modules/api/handlers/entries.cfc":       handler,
		"modules/api/handlers/unused.cfc":        handler,
		"modules/admin/handlers/gone.cfc":        handler,
		"modules/admin/config/Router.cfc":        `component { function configure(){ route( "/a", "entries.index" ); } }`,
		"modules/shop/ModuleConfig.cfc":          `component { function configure(){} }`,
		"modules/shop/handlers/api/baskets.cfc":  handler,
		"modules/shop/config/Router.cfc":         `component { function configure(){ route( "/b", "api.baskets.index" ); } }`,
		"modules/shop/models/uses/something.cfc": `component { function f(){ new modules.admin.handlers.gone().index(); } }`,
	} {
		writeTestFile(t, filepath.Join(dir, filepath.FromSlash(name)), src)
	}

	got := map[string]string{}

	res := scanRoutes([]string{dir}, true)
	for i := range res.declarative {
		got[res.declarative[i].Pattern] = res.declarative[i].Target
	}

	for pattern, want := range map[string]string{
		"/":        "handlers/main.cfc#index()",
		"/m":       "",
		"/entries": "modules/api/handlers/entries.cfc#index()",
		"/gone":    "",
		"/a":       "modules/admin/handlers/entries.cfc#index()",
		"/b":       "modules/shop/handlers/api/baskets.cfc#index()",
	} {
		if got[pattern] != want {
			t.Errorf("%s leads to %q, want %q", pattern, got[pattern], want)
		}
	}
}
