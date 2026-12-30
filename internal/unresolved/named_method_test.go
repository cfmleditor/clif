package unresolved

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

// A method called by name is reported when the component does not have it, and
// only then: a computed name, and a receiver nobody knows, say nothing.
func TestAMissingMethodCalledByNameIsReported(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	files := writeDIFixture(t, dir, map[string]string{
		"Svc.cfc": `component accessors=true { property name="total"; function save(){} }`,
		"Any.cfc": `component { function onMissingMethod(){} }`,
		"Page.cfc": `<cfcomponent>
<cffunction name="run">
	<cfargument name="given">
	<cfset var svc = new Svc()>
	<cfset var open = new Any()>
	<cfinvoke component="Svc" method="save">
	<cfinvoke component="Svc" method="sav1">
	<cfinvoke component="#svc#" method="sav2">
	<cfset invoke( svc, "sav3" )>
	<cfset svc[ "sav4" ]()>
	<cfset invoke( svc, "getTotal" )>
	<cfset invoke( svc, "sav" & arguments.given )>
	<cfset invoke( open, "anything" )>
	<cfset invoke( arguments.given, "unknown" )>
	<cfinvoke method="run">
	<cfinvoke method="sav5">
	<cfinvoke webservice="http://example.com/a?wsdl" method="soap">
</cffunction>
</cfcomponent>`,
	})

	rep := Scan(vfs.OS{}, files, []string{filepath.Join(dir, "Page.cfc")}, &Options{WorkspaceFolders: []string{dir}})

	var got []string
	for i := range rep.Calls {
		got = append(got, rep.Calls[i].Function)
	}

	slices.Sort(got)

	if want := []string{"sav1", "sav2", "sav3", "sav4", "sav5"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
