package resolve

import "testing"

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

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "app/models/User.cfc"), map[string]string{
		"signIn": "", "hashPassword": "", "sessionOnly": "not found in extends chain",
		"frozen": "not found in extends chain", "init": "not found in extends chain", "secret": "not found in extends chain",
		"missing": "not found in extends chain",
	})
	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "app/controllers/Users.cfc"), map[string]string{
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

			got := reasonsWith(t, &Resolver{}, dir, "app/models/User.cfc")
			if got["signIn"] != tc.model {
				t.Errorf("model: signIn = %q, want %q", got["signIn"], tc.model)
			}

			got = reasonsWith(t, &Resolver{}, dir, "app/controllers/Users.cfc")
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

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "app/views/users/index.cfm"), map[string]string{
		"signIn": "no qualifier, not in file",
	})

	bare := t.TempDir()
	writeFiles(t, bare, map[string]string{
		"app/models/User.cfc": `component { function config() { signIn(); } }`,
	})
	expectReasons(t, reasonsWith(t, &Resolver{}, bare, "app/models/User.cfc"), map[string]string{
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

	got := reasonsWith(t, &Resolver{}, dir, "app/models/User.cfc")
	if got["init"] == "" {
		t.Error("init resolved through a plugin")
	}
}

// A ServiceProvider plugin is skipped by the loader: its functions are never
// mixed in, whatever the target.
func TestAServiceProviderPluginMixesNothingIn(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, pluginApp(`implements="wheels.ServiceProviderInterface"`, ``))

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "app/models/User.cfc"), map[string]string{
		"signIn": "not found in extends chain",
	})
	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "app/controllers/Users.cfc"), map[string]string{
		"signIn": "not found in extends chain",
	})
}
