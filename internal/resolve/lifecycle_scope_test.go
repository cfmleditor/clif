package resolve

import "testing"

func TestLifecycleScopeAlias(t *testing.T) {
	t.Run("Application.cfc onSessionEnd and onApplicationEnd appScope", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"Bootstrap.cfc": `component {
	function onSessionEnd() {}
	function onApplicationEnd() {}
}`,
			"UserSession.cfc": `component {
	function logout() {}
}`,
			"Application.cfc": `component {
	function onApplicationStart() {
		application.cbBootstrap = new Bootstrap();
		session.currentUser = new UserSession();
	}
	function onSessionEnd( struct sessionScope, struct appScope ) {
		arguments.appScope.cbBootStrap.onSessionEnd( argumentCollection = arguments );
		arguments.appScope.cbBootStrap.missingMethod();
		arguments.sessionScope.currentUser.logout();
	}
	function onApplicationEnd( struct appScope ) {
		arguments.appScope.cbBootstrap.onApplicationEnd( arguments.appScope );
		appScope.cbBootstrap.onApplicationEnd( appScope );
	}
}`,
		})

		expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Application.cfc"), map[string]string{
			"arguments.appScope.cbBootStrap.onSessionEnd":     "",
			"arguments.appScope.cbBootStrap.missingMethod":    "method 'missingMethod' not found in Bootstrap",
			"arguments.sessionScope.currentUser.logout":       "",
			"arguments.appScope.cbBootstrap.onApplicationEnd": "",
			"appScope.cbBootstrap.onApplicationEnd":           "",
		})
	})

	t.Run("included lifecycle cfm template arguments.ApplicationScope", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"PluginManager.cfc": `component {
	function announceEvent( eventName ) {}
}`,
			"Application.cfc": `component {
	function onApplicationStart() {
		application.pluginManager = new PluginManager();
	}
}`,
			"onSessionEnd_include.cfm": `<cfscript>
arguments.ApplicationScope.pluginManager.announceEvent("onGlobalSessionEnd");
arguments.ApplicationScope.pluginManager.notAMethod();
</cfscript>`,
		})

		expectReasons(t, reasonsWith(t, &Resolver{}, dir, "onSessionEnd_include.cfm"), map[string]string{
			"arguments.ApplicationScope.pluginManager.announceEvent": "",
			"arguments.ApplicationScope.pluginManager.notAMethod":    "method 'notAMethod' not found in PluginManager",
		})
	})
}
