package resolve

import (
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/vfs"
)

// TestACallAfterANegatedCheckThatLeavesIsNotMissing: a function that returns
// when its object lacks a method, `<cfif NOT structKeyExists( u, "hasRole" )>
// <cfreturn false></cfif>`, calls u.hasRole() after it knowing it is there:
// the object is one of several kinds, and the declared one lacks it. Every
// branch before the check must leave too, the check must be the whole
// condition, and the call must be in the block the if is in.
func TestACallAfterANegatedCheckThatLeavesIsNotMissing(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"User.cfc": `component { function own() {} }`,
		"Tags.cfc": `<cfcomponent>
	<cffunction name="plain">
		<cfset var u = new User()>
		<cfif NOT StructKeyExists(u,"tagPlain")>
			<cfreturn false />
		</cfif>
		<cfif true>
			<cfset x = 1>
		<cfelse>
			<cfreturn u.tagPlain()>
		</cfif>
	</cffunction>
	<cffunction name="elseIf">
		<cfset var u = new User()>
		<cfif arguments.audit>
			<cfreturn 1>
		<cfelseif NOT structKeyExists( u, "tagElseIf" )>
			<!--- not one that can --->
			<cfthrow message="no">
		</cfif>
		<cfreturn u.tagElseIf()>
	</cffunction>
	<cffunction name="earlierStays">
		<cfset var u = new User()>
		<cfif arguments.audit>
			<cfset x = 1>
		<cfelseif NOT structKeyExists( u, "tagEarlierStays" )>
			<cfreturn false>
		</cfif>
		<cfreturn u.tagEarlierStays()>
	</cffunction>
	<cffunction name="stays">
		<cfset var u = new User()>
		<cfif NOT structKeyExists( u, "tagStays" )>
			<cfreturn false>
			<cfset x = 1>
		</cfif>
		<cfset u.tagStays()>
	</cffunction>
	<cffunction name="joined">
		<cfset var u = new User()>
		<cfif NOT structKeyExists( u, "tagJoined" ) AND arguments.x>
			<cfreturn false>
		</cfif>
		<cfset u.tagJoined()>
	</cffunction>
	<cffunction name="otherBlock">
		<cfset var u = new User()>
		<cfif arguments.x>
			<cfif NOT structKeyExists( u, "tagOtherBlock" )>
				<cfreturn false>
			</cfif>
		<cfelse>
			<cfset u.tagOtherBlock()>
		</cfif>
	</cffunction>
	<cffunction name="inside">
		<cfset var u = new User()>
		<cfif NOT structKeyExists( u, "tagInside" )>
			<cfset u.tagInside()>
			<cfreturn false>
		</cfif>
	</cffunction>
</cfcomponent>`,
		"Script.cfc": `component {
	function plain() {
		var u = new User();
		if ( !structKeyExists( u, "scriptPlain" ) ) {
			log( "none; }" );
			return false;
		}
		return u.scriptPlain();
	}
	function bare() {
		var u = new User();
		if ( not u.keyExists( "scriptBare" ) ) throw( "no" );
		u.scriptBare();
	}
	function defined() {
		var u = new User();
		if ( !isDefined( "u.scriptDefined" ) ) return;
		u.scriptDefined();
	}
	function stays() {
		var u = new User();
		if ( !structKeyExists( u, "scriptStays" ) ) {
			return;
			u.own();
		}
		u.scriptStays();
	}
	function closure() {
		var u = new User();
		[ 1 ].each( function() {
			if ( !structKeyExists( u, "scriptClosure" ) ) return;
		} );
		u.scriptClosure();
	}
	function cases( k ) {
		var u = new User();
		switch ( k ) {
			case 1:
				if ( !structKeyExists( u, "scriptCase" ) ) return;
				break;
			case 2:
				u.scriptCase();
		}
	}
	function elseIf() {
		var u = new User();
		if ( arguments.x ) {
			u.own();
		} else if ( !structKeyExists( u, "scriptElseIf" ) ) {
			return;
		}
		u.scriptElseIf();
	}
}`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Tags.cfc"), map[string]string{
		"u.tagPlain":        "",
		"u.tagElseIf":       "",
		"u.tagEarlierStays": "method 'tagEarlierStays' not found in User",
		"u.tagStays":        "method 'tagStays' not found in User",
		"u.tagJoined":       "method 'tagJoined' not found in User",
		"u.tagOtherBlock":   "method 'tagOtherBlock' not found in User",
		"u.tagInside":       "method 'tagInside' not found in User",
	})
	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Script.cfc"), map[string]string{
		"u.scriptPlain":   "",
		"u.scriptBare":    "",
		"u.scriptDefined": "",
		"u.scriptStays":   "method 'scriptStays' not found in User",
		"u.scriptClosure": "method 'scriptClosure' not found in User",
		"u.scriptCase":    "method 'scriptCase' not found in User",
		"u.scriptElseIf":  "method 'scriptElseIf' not found in User",
	})
}

// TestExplainNamesTheExistsCheck: the trace of a call a check guards quotes
// the check and its line, for a block that holds the call and for a negated
// check whose branch leaves.
func TestExplainNamesTheExistsCheck(t *testing.T) {
	text := `component {
	function f( cfg ) {
		if ( structKeyExists( cfg, "onA" ) ) {
			cfg.onA();
		}
		if ( !structKeyExists( cfg, "onB" ) ) return;
		cfg.onB();
	}
}`
	pr := parser.Parse("file:///ws/G.cfc", text)
	r := &Resolver{FS: vfs.OS{}}

	for _, c := range []struct {
		method string
		line   int
		want   string
	}{
		{"onA", 3, `inside the block of ` + "`" + `structKeyExists( cfg, "onA" )` + "`" + ` (line 3)`},
		{"onB", 6, `after ` + "`" + `structKeyExists( cfg, "onB" )` + "`" + ` (line 6), whose branch leaves`},
	} {
		got := r.existsCheckGuarding(pr, "cfg", c.method, c.line)
		if !strings.HasPrefix(got, c.want) {
			t.Errorf("%s: %q, want it to start %q", c.method, got, c.want)
		}
	}
}
