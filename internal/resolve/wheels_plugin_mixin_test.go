package resolve

import (
	"testing"

	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/vfs"
)

// pluginApp is an application with one plugin, auth, whose header and
// manifest the cases vary; the calls are made from a model, a controller and a
// view, so each case shows which kinds the plugin reaches.
func pluginApp(authHeader, manifest string) map[string]string {
	return map[string]string{
		"plugins/auth/auth.cfc": `component ` + authHeader + ` {
	public function init() {}
	public function hashPassword() mixin="model" {}
	public function signIn() {}
	public function sessionOnly() mixin="controller" {}
	public function frozen() mixin="none" {}
	private function secret() {}
}`,
		"plugins/auth/plugin.json": manifest,
		"app/models/User.cfc": `component extends="Model" {
	function config() {
		signIn();
		hashPassword();
		sessionOnly();
		frozen();
		init();
		secret();
		missing();
	}
}`,
		"app/controllers/Users.cfc": `component extends="Controller" {
	function index() {
		signIn();
		sessionOnly();
		hashPassword();
	}
}`,
		"app/views/users/index.cfm": `<cfoutput>#signIn()#</cfoutput>`,
		"Model.cfc":                 `component {}`,
		"Controller.cfc":            `component {}`,
	}
}

// With no declared target a plugin's functions are mixed into every kind, as
// the loader's "global" default has them, except the functions it marks none.
func TestAPluginWithNoTargetMixesIntoEveryKind(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, pluginApp(``, ``))

	expectReasons(t, reasonsWith(t, &Resolver{WheelsPlugins: true}, dir, "app/models/User.cfc"), map[string]string{
		"signIn": "", "hashPassword": "", "sessionOnly": "not found in extends chain",
		"frozen": "not found in extends chain", "init": "not found in extends chain", "secret": "not found in extends chain",
		"missing": "not found in extends chain",
	})
	expectReasons(t, reasonsWith(t, &Resolver{WheelsPlugins: true}, dir, "app/controllers/Users.cfc"), map[string]string{
		"signIn": "", "sessionOnly": "", "hashPassword": "not found in extends chain",
	})
}

// The component's mixin attribute narrows the target; plugin.json's mixins
// overrides it; the function's own attribute overrides both.
func TestAPluginsMixinTargetIsTheLoadersCascade(t *testing.T) {
	cases := []struct {
		name, header, manifest string
		model, controller      string
	}{
		{"component attribute", `mixin="controller"`, ``, "not found in extends chain", ""},
		{"plugin.json overrides the attribute", `mixin="controller"`, `{"mixins":"model"}`, "", "not found in extends chain"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			files := pluginApp(tc.header, tc.manifest)
			writeFiles(t, dir, files)

			got := reasonsWith(t, &Resolver{WheelsPlugins: true}, dir, "app/models/User.cfc")
			if got["signIn"] != tc.model {
				t.Errorf("model: signIn = %q, want %q", got["signIn"], tc.model)
			}

			got = reasonsWith(t, &Resolver{WheelsPlugins: true}, dir, "app/controllers/Users.cfc")
			if got["signIn"] != tc.controller {
				t.Errorf("controller: signIn = %q, want %q", got["signIn"], tc.controller)
			}
		})
	}
}

// A call outside the kinds a plugin mixes into is still reported, and one with
// no plugins folder above it reaches no plugin at all.
func TestAPluginMixinReachesOnlyControllersModelsAndTests(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, pluginApp(``, ``))

	expectReasons(t, reasonsWith(t, &Resolver{WheelsPlugins: true}, dir, "app/views/users/index.cfm"), map[string]string{
		"signIn": "no qualifier, not in file",
	})

	bare := t.TempDir()
	writeFiles(t, bare, map[string]string{
		"app/models/User.cfc": `component { function config() { signIn(); } }`,
	})
	expectReasons(t, reasonsWith(t, &Resolver{WheelsPlugins: true}, bare, "app/models/User.cfc"), map[string]string{
		"signIn": "no qualifier, not in file",
	})
}

// init and the other lifecycle hooks are never mixed in, whatever the target.
func TestAPluginsLifecycleHooksAreNotMixedIn(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, pluginApp(``, ``))

	if !wheelsPluginLifecycle["init"] {
		t.Fatal("init is not a lifecycle hook")
	}

	got := reasonsWith(t, &Resolver{WheelsPlugins: true}, dir, "app/models/User.cfc")
	if got["init"] == "" {
		t.Error("init resolved through a plugin")
	}
}

// A ServiceProvider plugin is skipped by the loader: its functions are never
// mixed in, whatever the target.
func TestAServiceProviderPluginMixesNothingIn(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, pluginApp(`implements="wheels.ServiceProviderInterface"`, ``))

	expectReasons(t, reasonsWith(t, &Resolver{WheelsPlugins: true}, dir, "app/models/User.cfc"), map[string]string{
		"signIn": "not found in extends chain",
	})
	expectReasons(t, reasonsWith(t, &Resolver{WheelsPlugins: true}, dir, "app/controllers/Users.cfc"), map[string]string{
		"signIn": "not found in extends chain",
	})
}

// The attribute is read from the declaration as the parser reads it: neither
// what is written in a comment, a default value or another attribute, nor the
// blanks before the parameter list, hide a function's or a component's target.
func TestAPluginsTargetIsReadFromItsDeclaration(t *testing.T) {
	const reported = "not found in extends chain"

	cases := []struct {
		name, plugin      string
		model, controller string
	}{
		{"brace in the comment above", "/** A component for {things} */\ncomponent mixin=\"model\" { public function signIn() {} }", "", reported},
		{"component in a comment", "// this component { is old\ncomponent mixin=\"model\" { public function signIn() {} }", "", reported},
		{"struct default", `component { public function signIn(struct o = {}) mixin="model" {} }`, "", reported},
		{"space before the parameters", `component { public function signIn (a) mixin="model" {} }`, "", reported},
		{"declaration spelled in a comment", "component {\n// function signIn() {\npublic function signIn() mixin=\"model\" {} }", "", reported},
		{"attribute spelled in a hint", `component hint="set mixin='controller' here" mixin="model" { public function signIn() {} }`, "", reported},
		{"bare value", `component { public function signIn() mixin=model {} }`, "", reported},
		{"list", `component mixin="model, controller" { public function signIn() {} }`, "", ""},
		{"global in a list is no kind", `component mixin="global,model" { public function signIn() {} }`, "", reported},
		{"remote function", `component { remote function signIn() {} }`, "", ""},
		{"tag, global", `<cfcomponent output="false"><cffunction name="signIn" access="public"><cfreturn 1></cffunction></cfcomponent>`, "", ""},
		{"tag, no access", `<cfcomponent><cffunction name="signIn"><cfreturn 1></cffunction></cfcomponent>`, "", ""},
		{"tag, private", `<cfcomponent><cffunction name="signIn" access="private"><cfreturn 1></cffunction></cfcomponent>`, reported, reported},
		{"tag, component target", `<!--- a component ---><cfcomponent mixin="model"><cffunction name="signIn"><cfreturn 1></cffunction></cfcomponent>`, "", reported},
		{"tag, function target after an argument of its name", `<cfcomponent><cffunction name="other"><cfargument name="signIn"></cffunction>` +
			`<cffunction name="signIn" mixin="model"><cfreturn 1></cffunction></cfcomponent>`, "", reported},
		{"tag, service provider", `<cfcomponent implements="wheels.ServiceProviderInterface"><cffunction name="signIn"></cffunction></cfcomponent>`, reported, reported},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			files := pluginApp(``, ``)
			files["plugins/auth/auth.cfc"] = tc.plugin
			writeFiles(t, dir, files)

			if got := reasonsWith(t, &Resolver{WheelsPlugins: true}, dir, "app/models/User.cfc"); got["signIn"] != tc.model {
				t.Errorf("model: signIn = %q, want %q", got["signIn"], tc.model)
			}

			if got := reasonsWith(t, &Resolver{WheelsPlugins: true}, dir, "app/controllers/Users.cfc"); got["signIn"] != tc.controller {
				t.Errorf("controller: signIn = %q, want %q", got["signIn"], tc.controller)
			}
		})
	}
}

// A plugins folder is Wheels' only in a Wheels application: one that names the
// preset, or whose component extends a Wheels one.
func TestAPluginsFolderOutsideWheelsMixesNothingIn(t *testing.T) {
	dir := t.TempDir()
	files := pluginApp(``, ``)
	writeFiles(t, dir, files)

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "app/controllers/Users.cfc"), map[string]string{
		"signIn": "not found in extends chain",
	})

	wheels := t.TempDir()
	files["wheels/Controller.cfc"] = `component {}`
	files["Controller.cfc"] = `component extends="wheels.Controller" {}`
	writeFiles(t, wheels, files)

	expectReasons(t, reasonsWith(t, &Resolver{}, wheels, "app/controllers/Users.cfc"), map[string]string{
		"signIn": "", "hashPassword": "not found in extends chain",
	})
}

// The preset reaches the resolver, and the resolver built from its settings.
func TestTheWheelsPresetTurnsPluginMixinsOn(t *testing.T) {
	for _, tc := range []struct {
		frameworks []string
		want       bool
	}{{[]string{"Wheels"}, true}, {[]string{"coldbox"}, false}, {nil, false}} {
		s := SettingsFromConfig(&config.Resolved{Frameworks: tc.frameworks}, nil)
		if r := NewResolver(vfs.OS{}, index.New(), &s); r.WheelsPlugins != tc.want || r.Settings().WheelsPlugins != tc.want {
			t.Errorf("%v: resolver %v, its settings %v, want %v", tc.frameworks, r.WheelsPlugins, r.Settings().WheelsPlugins, tc.want)
		}
	}
}
