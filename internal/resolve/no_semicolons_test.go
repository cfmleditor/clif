package resolve

import "testing"

// A module's settings end where their lines do: read on to the next ";", a
// ModuleConfig.cfc written without one gave no mapping and no namespace, and a
// component's second property was not there to inject.
func TestAModuleWrittenWithoutSemicolons(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"modules/users/ModuleConfig.cfc": `component {
	this.title = "Users"
	this.autoMapModels = true
	this.modelNamespace = "people"
	this.cfmapping = "usersModule"
	function configure(){}
}`,
		"modules/users/models/UserService.cfc": `component { function list() {} }`,
		"modules/users/lib/Util.cfc":           `component { function help() {} }`,
		"handlers/Main.cfc": `component {
	property name="log" inject="logbox"
	property name="users" inject="UserService@people"
	function index() {
		users.list()
		users.miss()
		var u = new usersModule.lib.Util()
		u.help()
		u.miss()
	}
}`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "handlers/Main.cfc"), map[string]string{
		"users.list": "",
		"users.miss": "method 'miss' not found in UserService@people",
		"u.help":     "",
		"u.miss":     "method 'miss' not found in usersModule.lib.Util",
	})
}
