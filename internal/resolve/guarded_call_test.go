package resolve

import "testing"

// TestACallTheCodeChecksForIsNotMissing: LogBox calls
// variables.config.onShutdown() only inside `if ( structKeyExists(
// variables.config, "onShutdown" ) )`, a convention its config may or may not
// follow. The same call outside the guarded block, after a negated guard or
// in its else, is still checked.
func TestACallTheCodeChecksForIsNotMissing(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Config.cfc": `component { function own() {} }`,
		"Box.cfc": `component {
	function f() {
		var c = new Config();
		if ( structKeyExists( c, "onShutdown" ) ) {
			c.onShutdown( this );
		}
		if ( c.keyExists( "onStart" ) ) c.onStart();
		if ( isDefined( "c.onLoad" ) ) {
			c.onLoad();
		} else {
			c.onLoadElse();
		}
		if ( !structKeyExists( c, "onNegated" ) ) {
			c.onNegated();
		}
		if ( structKeyExists( c, "onAfter" ) ) {
			c.own();
		}
		c.onAfter();
	}
}`,
		"page.cfm": `<cfset c = new Config()>
<cfif structKeyExists( c, "onTag" )>
	<cfif true><cfset x = 1></cfif>
	<cfset c.onTag()>
</cfif>
<cfset c.onTagAfter()>
<cfif structKeyExists( c, "onTagAfter" )></cfif>`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Box.cfc"), map[string]string{
		"c.onShutdown": "",
		"c.onStart":    "",
		"c.onLoad":     "",
		"c.onLoadElse": "method 'onLoadElse' not found in Config",
		"c.onNegated":  "method 'onNegated' not found in Config",
		"c.onAfter":    "method 'onAfter' not found in Config",
	})
	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "page.cfm"), map[string]string{
		"c.onTag":      "",
		"c.onTagAfter": "method 'onTagAfter' not found in Config",
	})
}

// TestATypeCheckSaysWhatTheObjectIs: Mura's pluginManager is handed an event
// or a MuraScope, and inside `<cfif variables.utility.checkForInstanceOf(
// arguments.event, "mura.MuraScope" )>` calls arguments.event.event(), which
// only the MuraScope declares. The call is checked against the component the
// guard names; outside the guard, or under a negated one, it is not.
func TestATypeCheckSaysWhatTheObjectIs(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Event.cfc": `component { function getValue() {} }`,
		"Scope.cfc": `component { function event() {} }`,
		"Manager.cfc": `<cfcomponent>
<cffunction name="announce">
	<cfargument name="ev" type="Event">
	<cfif variables.utility.checkForInstanceOf(arguments.ev, "Scope")>
		<cfset arguments.ev.event()>
		<cfset arguments.ev.notOnScope()>
	</cfif>
</cffunction>
<cffunction name="negated">
	<cfargument name="neg" type="Event">
	<cfif not isInstanceOf(arguments.neg, "Scope")>
		<cfset arguments.neg.event()>
	</cfif>
</cffunction>
<cffunction name="after">
	<cfargument name="aft" type="Event">
	<cfif isInstanceOf(arguments.aft, "Scope")></cfif>
	<cfset arguments.aft.event()>
</cffunction>
</cfcomponent>`,
	})

	expectReasons(t, reasonsIn(t, dir, "Manager.cfc"), map[string]string{
		"arguments.ev.event":      "",
		"arguments.ev.notOnScope": "method 'notOnScope' not found in Event",
		"arguments.neg.event":     "method 'event' not found in Event",
		"arguments.aft.event":     "method 'event' not found in Event",
	})
}

// TestAGuardOnAChainedReceiverGuardsTheSameChain: `<cfif StructKeyExists(
// arguments.context.getUser(), "setPreviewCSS" )>` guards
// `arguments.context.getUser().setPreviewCSS()`. The guard was read against
// the call's variable alone (`arguments.context`), which it never names, so
// the call was reported missing from what getUser returns. The receiver is the
// chain as written; a different method, or the chain outside the block, is
// still checked.
func TestAGuardOnAChainedReceiverGuardsTheSameChain(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"User.cfc": `component { function getName() {} }`,
		"Ctx.cfc":  `component { User function getUser() { return new User(); } }`,
		"Page.cfc": `<cfcomponent>
<cffunction name="clear">
	<cfargument name="context" type="Ctx">
	<cfif StructKeyExists(ARGUMENTS.context.getUser(), "setPreviewCSS")>
		<cfset ARGUMENTS.context.getUser().setPreviewCSS(StructNew())>
		<cfset ARGUMENTS.context.getUser().setWrongName()>
	</cfif>
	<cfset ARGUMENTS.context.getUser().setOutside()>
	<cfif StructKeyExists(ARGUMENTS.context, "setOnContext")>
		<cfset ARGUMENTS.context.getUser().setOnContext()>
	</cfif>
</cffunction>
</cfcomponent>`,
		"Script.cfc": `component {
	function clear( Ctx context ) {
		if ( structKeyExists( arguments.context.getUser(), "setPreviewCSS" ) ) {
			arguments.context.getUser().setPreviewCSS( {} );
		}
		arguments.context.getUser().setOutside();
	}
}`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Page.cfc"), map[string]string{
		"ARGUMENTS.context.getUser.setPreviewCSS": "",
		"ARGUMENTS.context.getUser.setWrongName":  "method 'setWrongName' not found in User",
		"ARGUMENTS.context.getUser.setOutside":    "method 'setOutside' not found in User",
		"ARGUMENTS.context.getUser.setOnContext":  "method 'setOnContext' not found in User",
	})
	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Script.cfc"), map[string]string{
		"arguments.context.getUser.setPreviewCSS": "",
		"arguments.context.getUser.setOutside":    "method 'setOutside' not found in User",
	})
}

// Optional hooks are called on untyped callback bags in TestBox runners.
func TestDirectGuardOnUntypedCallback(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"Runner.cfc": `
  component {
 function run(any callbacks, any other, boolean force=false) {
  if ( structKeyExists( arguments.callbacks, "onSpecStart" ) ) {
   arguments.callbacks.onSpecStart(this);
  }
  if ( attributes.callbacks.keyExists("onSpecEnd") ) { attributes.callbacks.onSpecEnd(); }
  if ( structKeyExists(arguments.callbacks,"onDone") ) { arguments.callbacks.onDon(); }
  if ( structKeyExists(arguments.other,"onOther") ) { arguments.callbacks.onOther(); }
  if ( !structKeyExists(arguments.callbacks,"onAbsent") ) { arguments.callbacks.onAbsent(); }
  if ( structKeyExists(arguments.callbacks,"onMaybe") || force ) { arguments.callbacks.onMaybe(); }
  if ( structKeyExists(arguments.callbacks,"onOutside") ) {} arguments.callbacks.onOutside();
  if ( structKeyExists(arguments.callbacks,"onChange") ) { arguments.callbacks = {}; arguments.callbacks.onChange(); }
 }
}`})
	got := reasonsWith(t, &Resolver{}, dir, "Runner.cfc")

	expectReasons(t, got, map[string]string{"arguments.callbacks.onSpecStart": "", "attributes.callbacks.onSpecEnd": ""})

	for _, name := range []string{"onDon", "onOther", "onAbsent", "onMaybe", "onOutside", "onChange"} {
		if got["arguments.callbacks."+name] == "" {
			t.Errorf("expected finding for %s, got %v", name, got)
		}
	}
}

// FW/1 installs a method on an untyped bean and invokes it by its new name.
func TestCallbackAssignedFromDeclaredFunction(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"Proxy.cfc": `component {
	function install() {}
	function run(any target, boolean accept) {
		// Install the proxy.
		arguments.target.$inject = variables.install;
		arguments.target.$inject();
		local.a.b.c.d = install;
		local.a.b.c.d();
		arguments.target.typo = unknown;
		arguments.target.typo();
		arguments.target.scalar = 42;
		arguments.target.scalar();
		arguments.target.changed = install;
		arguments.target.changed = 1;
		arguments.target.changed();
		if (accept) { arguments.target.maybe = install; }
		arguments.target.maybe();
		arguments.target.removed = install;
		structDelete(arguments.target, "removed");
		arguments.target.removed();
		arguments.target.lost = install;
		arguments.target = {};
		arguments.target.lost();
	}
}`})
	got := reasonsWith(t, &Resolver{}, dir, "Proxy.cfc")
	expectReasons(t, got, map[string]string{"arguments.target.$inject": "", "local.a.b.c.d": ""})

	for _, name := range []string{"typo", "scalar", "changed", "maybe", "removed", "lost"} {
		if got["arguments.target."+name] == "" {
			t.Errorf("expected finding for %s, got %v", name, got)
		}
	}
}
