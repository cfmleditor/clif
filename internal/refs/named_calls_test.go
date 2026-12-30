package refs

import (
	"slices"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
)

// NamedCalls is the calls whose method is written out as a string. A name that
// is computed is none, nor is what a <cfinvoke> calls on a web service.
func TestNamedCalls(t *testing.T) {
	t.Parallel()

	const src = `<cfcomponent>
<cffunction name="run">
	<cfinvoke component="Svc" method="tag">
	<cfinvoke component="Svc" method="#name#">
	<cfinvoke webservice="http://example.com/a?wsdl" method="soap">
	<cfinvoke method="own">
	<cfset invoke( svc, "written" )>
	<cfset invoke( svc, "written_too", {} )>
	<cfset invoke( svc, "get" & key )>
	<cfset svc[ "keyed" ]()>
	<cfset svc[ "get" & key ]()>
	<cfset arrayMap( rows, passed )>
</cffunction>
<cfscript>
	function script() {
		cfinvoke( component = "Svc", method = "attribute" );
		cfinvoke( component = "Svc", method = "get" & key );
		cfinvoke( webservice = "http://example.com/a?wsdl", method = "soap" );
	}
</cfscript>
</cfcomponent>`

	pr := parser.ParseWithOptions("file:///w/Page.cfc", src, &parser.ParseOptions{ExtractCalls: true})

	var got []string
	for _, c := range NamedCalls("/w/Page.cfc", pr) {
		got = append(got, c.FuncName)
	}

	slices.Sort(got)

	if want := []string{"attribute", "keyed", "own", "tag", "written", "written_too"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
