package server

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/config"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
)

// What each way of writing an event or a view links to, and warns of. 30 of
// the 31 warnings on ContentBox were wrong: a view of the module the call
// names, a URL below a module's entry point, an action the handler inherits,
// an example in a comment, and a value in args.
func TestWhatARouteCallNames(t *testing.T) {
	root := t.TempDir()
	on := true

	s := newTestServer()
	s.workspaceRoots = []string{root}

	const handler = "component {\n\tfunction index( event, rc, prc ) {}\n\tfunction save( event, rc, prc ) {}\n}\n"

	for rel, src := range map[string]string{
		"handlers/Main.cfc":                       handler,
		"handlers/Base.cfc":                       "component {\n\tfunction pager( event, rc, prc ) {}\n}\n",
		"handlers/Entries.cfc":                    "component extends=\"Base\" {\n\tfunction index( event, rc, prc ) {}\n}\n",
		"handlers/Rest.cfc":                       "component extends=\"cborm.models.resources.BaseHandler\" {}\n",
		"handlers/Own.cfc":                        "component extends=\"vendor.notHere.Handler\" {}\n",
		"views/home.cfm":                          "x",
		"views/main/index.cfm":                    "x",
		"modules_app/shop/ModuleConfig.cfc":       "component { this.entryPoint = \"/store/front\"; function configure() {} }",
		"modules_app/shop/handlers/Cart.cfc":      handler,
		"modules_app/shop/views/cart/index.cfm":   "x",
		"modules_app/events/ModuleConfig.cfc":     "component { this.entryPoint = \"events:home.index\"; function configure() {} }",
		"modules_app/events/handlers/Tickets.cfc": handler,
	} {
		file := filepath.Join(root, filepath.FromSlash(rel))
		writeTestFile(t, file, src)

		if strings.HasSuffix(rel, ".cfc") {
			s.index.IndexFile(cfpath.ToURI(file), src)
		}
	}

	resolved := config.Resolve(&config.JSON{Frameworks: []string{"coldbox"}, Features: &config.Features{RouteDiagnostics: &on}}, root)
	s.Routes, s.Features = resolved.Routes, resolved.Features

	page := filepath.Join(root, "handlers", "Links.cfc")

	for _, c := range []struct{ call, link, warning string }{
		{call: `event.setView( view = "cart/index", module = "shop" )`, link: "modules_app/shop/views/cart/index.cfm"},
		{call: `view( module: 'shop', view: "cart/index" )`, link: "modules_app/shop/views/cart/index.cfm"},
		{call: `view( view = "main/index", module = "shop" )`, warning: "View route 'main/index' does not exist in the module 'shop'."},
		{call: `view( view = "main/index", module = "notHere" )`},
		{call: `view( view = "main/index", module = prc.name )`, link: "views/main/index.cfm"},
		{call: `view( view = "main/gone", module = prc.name )`},
		{call: `renderView( "main/index" )`, link: "views/main/index.cfm"},
		{call: `setView( view = "main/index", args = { path : "foo.bar", "k" : [ "a/b" ] }, cacheProvider = "x.y" )`, link: "views/main/index.cfm"},
		{call: `runEvent( event = "main.save", eventArguments = { a : "main.gone" } )`, link: "handlers/Main.cfc"},
		{call: `relocate( event = isNull( rc.next ) ? "main.save" : "gone.save" )`, link: "handlers/Main.cfc", warning: "Route target 'gone.save' does not exist (no handler 'handlers.gone' found)."},
		{call: `setView( "home" )`, link: "views/home.cfm"},
		{call: `setView( "nothome" )`},
		{call: `relocate( "main" )`, link: "handlers/Main.cfc"},
		{call: `relocate( "login" )`},
		{call: `event.buildLink( "store.front.cart.save" )`, link: "modules_app/shop/handlers/Cart.cfc"},
		{call: `event.buildLink( to = "store/front/cart" )`, link: "modules_app/shop/handlers/Cart.cfc"},
		{call: `event.buildLink( "store.front.terms.page" )`},
		{call: `runEvent( "store.front.cart.save" )`, warning: "Route target 'store.front.cart.save' does not exist (no handler 'handlers.store.front.cart' found)."},
		{call: `relocate( "entries.pager" )`, link: "handlers/Entries.cfc"},
		{call: `relocate( "entries.relocate" )`, warning: "Route action 'relocate' not found on 'handlers.entries'."},
		{call: `relocate( "rest.onInvalidRoute" )`, link: "handlers/Rest.cfc"},
		{call: `relocate( "rest.gone" )`}, // RestHandler has an onMissingAction
		{call: `relocate( "own.anything" )`},
		{call: `/* relocate( "gone.save" ) */ go()`},
	} {
		src := "component { function go() { " + c.call + "; } }"

		link := ""
		if got := s.routeLinks(page, src); len(got) == 1 && got[0].Target != nil {
			link, _ = cfpath.Under(cfpath.FromURI(string(*got[0].Target)), root)
		} else if len(got) > 1 {
			link = "several"
		}

		if link != c.link {
			t.Errorf("%s links to %q, want %q", c.call, link, c.link)
		}

		diags := s.routeDiagnosticsFor(page, src)

		warning := protocol.String("")
		if len(diags) > 0 {
			warning, _ = diags[0].Message.(protocol.String)
		}

		if string(warning) != c.warning || len(diags) > 1 {
			t.Errorf("%s warns %q (%d), want %q", c.call, warning, len(diags), c.warning)
		}
	}

	// The jump is to where the action is declared.
	src := `component { function go() { relocate( "entries.pager" ); } }`

	ref, ok := s.routeAtPosition(src, 0, strings.Index(src, "entries")+2)
	if locs := s.routeDefinitions(page, &ref); !ok || len(locs) != 1 || locs[0].URI != cfpath.ToURI(filepath.Join(root, "handlers", "Base.cfc")) || locs[0].Range.Start.Line != 1 {
		t.Errorf("an inherited action is at %+v", locs)
	}
}
