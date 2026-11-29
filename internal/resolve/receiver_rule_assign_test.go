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
