package server

import (
	"slices"
	"strings"
	"testing"

	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
)

// offeredIn is what completion offers at the | of code, as file's text.
func offeredIn(t *testing.T, a *routedApp, file, code string) string {
	t.Helper()

	at := strings.IndexByte(code, '|')
	text := code[:at] + code[at+1:]
	docURI := cfpath.ToURI(a.root + "/" + file)
	a.documents[docURI] = text

	got, err := a.handleCompletion(t.Context(), mustMarshal(protocol.CompletionParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
		Position:     protocol.Position{Line: uint32(strings.Count(code[:at], "\n")), Character: uint32(at - strings.LastIndexByte(code[:at], '\n') - 1)},
	}))
	if err != nil {
		t.Fatal(err)
	}

	list, ok := got.(*protocol.CompletionList)
	if !ok {
		t.Fatalf("got %T", got)
	}

	var labels []string

	for i := range list.Items {
		item := &list.Items[i]
		if item.Kind == protocol.CompletionItemKindClass || item.Kind == protocol.CompletionItemKindFile {
			labels = append(labels, item.Label)
		}
	}

	slices.Sort(labels)

	return strings.Join(labels, " ")
}

// A name that a framework finds a component or a layout by offered the scopes.
func TestCompletionOffersTheNamesFrameworksKnow(t *testing.T) {
	coldbox := wireBoxApp()
	coldbox["modules/shop/ModuleConfig.cfc"] = `component { this.title = "Shop"; function configure() {} }`
	coldbox["modules/shop/models/CartService.cfc"] = `component {}`
	coldbox["modules/shop/layouts/Shop.cfm"] = `x`
	coldbox["layouts/admin/Wide.cfm"] = `x`

	wheels := map[string]string{
		"config/routes.cfm":       `<cfscript>mapper().end();</cfscript>`,
		"app/models/Model.cfc":    `component extends="wheels.Model" {}`,
		"app/models/Category.cfc": `component extends="Model" {}`,
		"app/models/User.cfc":     `component extends="Model" {}`,
	}
	orm := map[string]string{
		"model/User.cfc":  `component persistent="true" { property name="id" fieldtype="id"; }`,
		"model/Post.cfc":  `component persistent="true" entityname="BlogPost" { property name="id" fieldtype="id"; }`,
		"model/Other.cfc": `component {}`,
	}
	fw1 := map[string]string{
		"Application.cfc":         `component extends="framework.one" { variables.framework = { diLocations = "model,controllers" }; }`,
		"model/services/user.cfc": `component {}`,
		"model/beans/person.cfc":  `component {}`,
		"model/userGateway.cfc":   `component {}`,
		"controllers/a.cfc":       `component accessors=true {}`,
		"model/Application.cfc":   `component {}`,
	}

	for _, c := range []struct {
		framework  string
		files      map[string]string
		file, code string
		want       string
	}{
		{"coldbox", coldbox, "handlers/a.cfc", "component {\n\tproperty name=\"x\" inject=\"|\";\n}", "Auth AuthService CartService@shop UserService"},
		{"coldbox", coldbox, "handlers/a.cfc", "component {\n\tproperty name=\"x\" inject=\"provider:cart|\";\n}", "CartService@shop"},
		{"coldbox", coldbox, "handlers/a.cfc", "component { function f() {\n\tgetInstance( \"us|\" );\n} }", "UserService"},
		{"coldbox", coldbox, "handlers/a.cfc", "component { function f() {\n\tx = getInstance( \"us|\n\ty = 1;\n} }", "UserService"},
		{"coldbox", coldbox, "handlers/a.cfc", "component { function f() {\n\tevent.setLayout( \"|\" );\n} }", "Main Other admin/Wide"},
		{"coldbox", coldbox, "handlers/a.cfc", "component { function f() {\n\tevent.setView( view=\"main/index\", layout=\"m|\" );\n} }", "Main admin/Wide"},
		{"coldbox", coldbox, "handlers/a.cfc", "component { function f() {\n\tevent.setLayout( name=\"|\", module=\"shop\" );\n} }", "Shop"},
		{"coldbox", coldbox, "config/Coldbox.cfc", "component { function f() {\n\tlayoutSettings = { defaultLayout : \"ma|\" };\n} }", "Main.cfm"},
		{"wheels", wheels, "app/controllers/A.cfc", "component { function f() {\n\tmodel( \"|\" );\n} }", "Category User"},
		{"wheels", wheels, "app/models/User.cfc", "component extends=\"Model\" { function config() {\n\thasMany( \"|\" );\n} }", "categories users"},
		{"wheels", wheels, "app/models/User.cfc", "component extends=\"Model\" { function config() {\n\tbelongsTo( name=\"c|\" );\n} }", "category"},
		{"", orm, "a.cfc", "component { function f() {\n\tentityNew( \"|\" );\n} }", "BlogPost User"},
		{"", orm, "a.cfc", "component { function f() {\n\tentityLoad( \"blog|\", {} );\n} }", "BlogPost"},
		{"fw1", fw1, "controllers/a.cfc", "component { function f() {\n\tgetBeanFactory().getBean( \"|\" );\n} }", "a aController person personBean user userGateway userService"},
		{"fw1", fw1, "controllers/a.cfc", "component accessors=true {\n\tproperty name=\"user|\";\n}", "user userGateway userService"},
		// None of these names one.
		{"", orm, "a.cfc", "component { function f() {\n\tx = \"|\";\n\tentityNew( \"User\" );\n} }", ""},
		{"", orm, "a.cfc", "component { function f() {\n\tmodel( \"|\" );\n} }", ""},
	} {
		if c.framework == "coldbox" {
			c.files["layouts/Other.cfm"] = "x"
		}

		a := newRoutedApp(t, c.framework, c.files)
		if got := offeredIn(t, a, c.file, c.code); got != c.want {
			t.Errorf("%s\ngot  %q\nwant %q", c.code, got, c.want)
		}
	}
}

func TestReferencesToAComponentByItsName(t *testing.T) {
	for _, c := range []struct {
		name, framework string
		files           map[string]string
		file, snippet   string
		want            []string
	}{
		{"a Wheels model", "wheels", map[string]string{
			"config/routes.cfm":     `<cfscript>mapper().end();</cfscript>`,
			"app/models/Tweet.cfc":  `component extends="Model" {}`,
			"app/models/User.cfc":   `component extends="Model" { function config() { hasMany( "tweets" ); } }`,
			"app/controllers/A.cfc": `component { function f() { t = model( "Tweet" ).new(); } }`,
		}, "app/controllers/A.cfc", `model( "Tw|eet"`, []string{"app/controllers/A.cfc:1:Tweet", "app/models/User.cfc:1:tweets"}},
		{"an entity", "", map[string]string{
			"model/Post.cfc": `component persistent="true" entityname="BlogPost" {}`,
			"a.cfc":          "component { function f() {\n\tvar p = entityNew( \"BlogPost\" );\n\tvar q = entityLoad( \"BlogPost\" );\n} }",
		}, "a.cfc", `entityNew( "Blog|Post"`, []string{"a.cfc:2:BlogPost", "a.cfc:3:BlogPost"}},
		{"a bean", "fw1", map[string]string{
			"Application.cfc":         `component extends="framework.one" { variables.framework = { diLocations = "model,controllers" }; }`,
			"model/services/user.cfc": `component {}`,
			"controllers/a.cfc":       "component accessors=true {\n\tproperty userService;\n\tfunction f() { getBeanFactory().getBean( \"userService\" ); }\n}",
		}, "controllers/a.cfc", `getBean( "user|Service"`, []string{"controllers/a.cfc:2:userService", "controllers/a.cfc:3:userService"}},
		{"a layout", "coldbox", wireBoxApp(), "handlers/main.cfc", `setLayout( "Ma|in"`, []string{
			"config/ColdBox.cfc:1:Main", "handlers/main.cfc:7:Main", "handlers/main.cfc:8:Main",
		}},
	} {
		a := newRoutedApp(t, c.framework, c.files)
		if got := a.references(t, c.file, c.snippet); !slices.Equal(got, c.want) {
			t.Errorf("%s:\ngot  %q\nwant %q", c.name, got, c.want)
		}
	}
}
