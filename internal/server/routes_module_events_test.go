package server

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/config"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
)

// `shop:api.Cart.save` is an event of the module shop, named by its folder or
// an alias: it had no link, no completion and no warning.
func TestAnEventOfAModuleIsFollowed(t *testing.T) {
	root := t.TempDir()
	on := true
	handler := "component {\n\tfunction index( event, rc, prc ) {}\n\tfunction save( event, rc, prc ) {}\n}\n"
	app := filepath.Join(root, "apps", "one")

	s := newTestServer()
	s.workspaceRoots = []string{root}

	at := func(base, rel string) string { return filepath.Join(base, filepath.FromSlash(rel)) }

	for file, src := range map[string]string{
		at(app, "handlers/Main.cfc"):                                  handler,
		at(app, "modules_app/shop/ModuleConfig.cfc"):                  `component { this.aliases = [ "store", "till" ]; function configure() {} }`,
		at(app, "modules_app/shop/handlers/Main.cfc"):                 handler,
		at(app, "modules_app/shop/handlers/api/v1/Cart.cfc"):          handler,
		at(app, "modules_app/shop/modules_app/tax/ModuleConfig.cfc"):  `component { this.aliases = "duty, vat"; function configure() {} }`,
		at(app, "modules_app/shop/modules_app/tax/handlers/Rate.cfc"): handler,
		at(root, "apps/two/modules_app/shop/ModuleConfig.cfc"):        `component { function configure() {} }`,
		at(root, "apps/two/modules_app/shop/handlers/Main.cfc"):       handler,
		at(root, "apps/two/modules_app/shop/handlers/OnlyInTwo.cfc"):  handler,
	} {
		writeTestFile(t, file, src)
		s.index.IndexFile(cfpath.ToURI(file), src)
	}

	resolved := config.Resolve(&config.JSON{Frameworks: []string{"coldbox"}, Features: &config.Features{RouteDiagnostics: &on}}, root)
	s.Routes, s.Features = resolved.Routes, resolved.Features

	page := at(app, "handlers/Links.cfc")
	source := func(event string) string { return "component { function go() { relocate( \"" + event + "\" ); } }" }

	for event, rel := range map[string]string{
		"shop:main.save":        "modules_app/shop/handlers/Main.cfc",
		"shop:main":             "modules_app/shop/handlers/Main.cfc",
		"Shop:api.v1.Cart.save": "modules_app/shop/handlers/api/v1/Cart.cfc",
		"till:api.v1.Cart":      "modules_app/shop/handlers/api/v1/Cart.cfc",
		"tax:Rate.save":         "modules_app/shop/modules_app/tax/handlers/Rate.cfc",
		"vat:Rate.save":         "modules_app/shop/modules_app/tax/handlers/Rate.cfc",
	} {
		want := cfpath.ToURI(at(app, rel))
		if got := s.routeLinks(page, source(event)); len(got) != 1 || got[0].Target == nil || *got[0].Target != want {
			t.Errorf("%s links to %+v, want %s", event, got, want)
		}

		if diags := s.routeDiagnosticsFor(page, source(event)); len(diags) != 0 {
			t.Errorf("%s: %+v", event, diags)
		}
	}

	for event, want := range map[string]string{
		"shop:api.v1.Cart.gone": "Route action 'gone' not found on 'handlers.api.v1.Cart' of the module.",
		"shop:Gone.save":        "Route target 'shop:Gone.save' does not exist (the module has no handler 'handlers.Gone').",
		// A module that is not here may be installed where it runs.
		"cbsecurity:Login.index": "",
		"http://example.com/a":   "",
	} {
		diags := s.routeDiagnosticsFor(page, source(event))
		if want == "" && len(diags) == 0 {
			continue
		}

		if len(diags) != 1 || diags[0].Message != protocol.String(want) {
			t.Errorf("%s: %+v, want %q", event, diags, want)
		}
	}

	// A file of another application, which may have a module of that name too.
	if diags := s.routeDiagnosticsFor(at(root, "apps/three/handlers/Links.cfc"), source("tax:Gone.save")); len(diags) != 0 {
		t.Errorf("another application's module is asked for: %+v", diags)
	}

	src := source("shop:")
	items := routeCompletionByLabel(completeAt(t, s, page, src, 0, uint32(strings.Index(src, "shop:")+len("shop:"))))

	for _, want := range []string{"shop:Main.save", "shop:api.v1.Cart.index"} {
		if _, ok := items[want]; !ok {
			t.Errorf("%s is not offered: %v", want, items)
		}
	}

	if edit, ok := items["shop:Main.save"].TextEdit.(*protocol.TextEdit); !ok || edit.NewText != "shop:Main.save" || int(edit.Range.Start.Character) != len("component { function go() { relocate( \"") {
		t.Errorf("the completion replaces %+v", items["shop:Main.save"].TextEdit)
	}
}
