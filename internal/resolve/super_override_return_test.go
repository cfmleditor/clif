package resolve

import "testing"

func TestSuperOverrideInheritsParentReturnComponent(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"ScheduledFuture.cfc": `component {
	boolean function cancel() { return true; }
}`,
		"ScheduledTask.cfc": `component {
	ScheduledFuture function start() {
		return new ScheduledFuture();
	}
}`,
		"ColdBoxScheduledTask.cfc": `component extends="ScheduledTask" {
	function start() {
		return super.start();
	}
}`,
		"Caller.cfc": `component {
	function run() {
		var t = new ColdBoxScheduledTask();
		var f = t.start();
		f.cancel();
		f.missing();
	}
}`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Caller.cfc"), map[string]string{
		"t.start":   "",
		"f.cancel":  "",
		"f.missing": "method 'missing' not found in ScheduledFuture",
	})
}

func TestMultiSegmentSharedScopeFromStartup(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"lib/Utils.cfc": `component { function formatDate() {} }`,
		"lib/Auth.cfc":  `component { function check() {} }`,
		"Application.cfc": `component {
	function onApplicationStart() {
		include "bootstrap.cfm";
		application.services.auth = new lib.Auth();
	}
}`,
		"bootstrap.cfm": `<cfset application.functions.general = createObject("component", "lib.Utils")>`,
		"pages/Use.cfc": `component {
	function run() {
		application.functions.general.formatDate();
		application.functions.general.missing();
		application.services.auth.check();
		application.services.auth.missing();
	}
}`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "pages/Use.cfc"), map[string]string{
		"application.functions.general.formatDate": "",
		"application.functions.general.missing":    "method 'missing' not found in lib.Utils",
		"application.services.auth.check":          "",
		"application.services.auth.missing":        "method 'missing' not found in lib.Auth",
	})
}
