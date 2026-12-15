package resolve

import "testing"

func TestStructMapCollectionElements(t *testing.T) {
	t.Run("service returning struct field of beans", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"User.cfc": `component {
	string function getEmail() { return ""; }
}`,
			"UserService.cfc": `component {
	variables.users = {};

	function init() {
		var u = new User();
		variables.users["1"] = u;
		return this;
	}

	function list() {
		return variables.users;
	}
}`,
			"View.cfm": `<cfscript>
svc = new UserService();
users = svc.list();
for ( id in users ) {
	u = users[id];
	u.getEmail();
	u.notAMethod();
}
</cfscript>`,
		})

		expectReasons(t, reasonsWith(t, &Resolver{}, dir, "View.cfm"), map[string]string{
			"u.getEmail":   "",
			"u.notAMethod": "method 'notAMethod' not found in User",
		})
	})

	t.Run("local struct map populated with components", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"Item.cfc": `component {
	function getTitle() {}
}`,
			"Page.cfc": `component {
	function run() {
		var items = {};
		items["a"] = new Item();
		for ( var k in items ) {
			var it = items[k];
			it.getTitle();
			it.missing();
		}
	}
}`,
		})

		expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Page.cfc"), map[string]string{
			"it.getTitle": "",
			"it.missing":  "method 'missing' not found in Item",
		})
	})

	t.Run("struct map callback second parameter is typed", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"Task.cfc": `component {
	function run() {}
}`,
			"Runner.cfc": `component {
	variables.tasks = {};
	function add( name ) {
		variables.tasks[ arguments.name ] = new Task();
	}
	function runAll() {
		variables.tasks.each( function( key, task ) {
			task.run();
			task.missing();
		} );
	}
}`,
		})

		expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Runner.cfc"), map[string]string{
			"task.run":     "",
			"task.missing": "method 'missing' not found in Task",
		})
	})
}
