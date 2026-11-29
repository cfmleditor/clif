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
