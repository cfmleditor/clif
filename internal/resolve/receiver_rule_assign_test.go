package resolve

import (
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
)

// A rule that types a receiver by its name says what the name holds, not
// what a method called on it returns. `<cfset dyn = factory.make()>` with a
// noFollow rule for factory (resolving to the conventional "nocheck") had dyn
// typed "nocheck", and every call on dyn was reported against a component
// that does not exist; dyn is dynamic, as factory is.
func TestAValueMadeByANoFollowReceiverIsDynamic(t *testing.T) {
	files := map[string]string{
		"A.cfc": `<cfcomponent>
	<cffunction name="run">
		<cfset var parsed = "">
		<cfset dynDoc = dynFactory.newBuilder()>
		<cfset parsed = dynDoc.parse("a")>
	</cffunction>
</cfcomponent>`,
	}

	reasons := reasonsFor(t, files, func(r *Resolver, _ string) {
		r.Resolvers = []parser.Resolver{
			{Match: `^dynFactory$|^other\$$`, Resolve: "nocheck", Prefix: "dynFactory|other", NoFollow: true},
		}
	})

	for _, key := range []string{"dynFactory.newBuilder", "dynDoc.parse"} {
		got, ok := reasons[key]
		if !ok {
			t.Fatalf("no call %s among %v", key, reasons)
		}

		if got != "" {
			t.Errorf("%s: %q, want accepted as dynamic", key, got)
		}
	}
}

// `<cfset style = doc.loadSheet()>`, where a rule types doc by its name alone:
// style holds what loadSheet returns, not doc's component. A rule that
// matches the call itself still says what the call returns.
func TestAMethodCallOnARuleTypedReceiverIsTypedByItsReturn(t *testing.T) {
	files := map[string]string{
		"lib/Doc.cfc": `<cfcomponent>
	<cffunction name="loadSheet">
		<cfreturn createObject("component", "lib.Sheet")>
	</cffunction>
	<cffunction name="makeTable"><cfreturn 1></cffunction>
	<cffunction name="untyped"><cfreturn 1></cffunction>
	<cffunction name="docOnly"></cffunction>
</cfcomponent>`,
		"lib/Sheet.cfc": `<cfcomponent>
	<cffunction name="formatValue"></cffunction>
</cfcomponent>`,
		"lib/Table.cfc": `<cfcomponent>
	<cffunction name="addRow"></cffunction>
</cfcomponent>`,
		"A.cfc": `<cfcomponent>
	<cffunction name="run">
		<cfset style = doc.loadSheet(path = "a.css")>
		<cfset style.formatValue("x")>
		<cfset tbl = doc.makeTable(2)>
		<cfset tbl.addRow()>
		<cfset same = doc>
		<cfset same.docOnly()>
		<cfset loose = doc.untyped()>
		<cfset loose.anything()>
	</cffunction>
</cfcomponent>`,
	}

	reasons := reasonsFor(t, files, func(r *Resolver, _ string) {
		r.Resolvers = []parser.Resolver{
			{Match: "doc.makeTable($1)", Resolve: "lib.Table", Prefix: "doc.makeTable"},
			{Match: `^doc(?:\(\))?$`, Resolve: "lib.Doc", Prefix: "doc"},
		}
	})

	for _, key := range []string{"style.formatValue", "tbl.addRow", "same.docOnly", "loose.anything"} {
		got, ok := reasons[key]
		if !ok {
			t.Fatalf("no call %s among %v", key, reasons)
		}

		if got != "" {
			t.Errorf("%s: %q, want resolved", key, got)
		}
	}
}

// `<cfset VARIABLES._doc = holder.doc>`, where a noFollow rule matches
// `holder.doc` itself: the variable holds what the rule says the value is,
// which is dynamic. It was given the rule's component, "nocheck", which names
// no file, and every later call on the variable was "component 'nocheck' does
// not exist". A rule's special value reaching a variable through an assignment
// is the same as the rule matching the variable.
func TestANoFollowValueAssignedToAVariableStaysDynamic(t *testing.T) {
	files := map[string]string{
		"A.cfc": `<cfcomponent>
	<cffunction name="init">
		<cfset holder = makeHolder()>
		<cfset VARIABLES._doc = holder.doc>
		<cfset copy = holder.doc>
		<cfset copy.close()>
		<cfset made = docFactory.build()>
		<cfset made.render()>
	</cffunction>
	<cffunction name="makeHolder"><cfreturn {}></cffunction>
	<cffunction name="run">
		<cfset VARIABLES._doc.topMargin()>
	</cffunction>
</cfcomponent>`,
	}

	script := map[string]string{
		"A.cfc": `component {
	function init() {
		holder = makeHolder();
		variables._doc = holder.doc;
	}
	function makeHolder() { return {}; }
	function run() {
		variables._doc.topMargin();
		var made = docFactory.build();
		made.render();
	}
}`,
	}

	rules := func(r *Resolver, _ string) {
		r.Resolvers = []parser.Resolver{
			{Match: `^holder\.doc$`, Resolve: "nocheck", Prefix: "holder.doc", NoFollow: true},
			{Match: "docFactory.build()", Resolve: "nocheck", Prefix: "docFactory.build", NoFollow: true},
		}
	}

	fromScript := reasonsFor(t, script, rules)
	for _, key := range []string{"variables._doc.topMargin", "made.render"} {
		if got, ok := fromScript[key]; !ok || got != "" {
			t.Errorf("script: %s: %q (found %v), want accepted as dynamic", key, got, ok)
		}
	}

	reasons := reasonsFor(t, files, rules)

	for _, key := range []string{"VARIABLES._doc.topMargin", "copy.close", "made.render"} {
		got, ok := reasons[key]
		if !ok {
			t.Fatalf("no call %s among %v", key, reasons)
		}

		if got != "" {
			t.Errorf("%s: %q, want accepted as dynamic", key, got)
		}
	}
}
