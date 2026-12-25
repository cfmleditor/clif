package lint

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestImplicitStructSeesAncestorsAndIncludes: a struct a parent component's
// init() creates, or that a template the file includes sets, is initialized
// for the file's own writes into it. One nothing creates is still reported.
func TestImplicitStructSeesAncestorsAndIncludes(t *testing.T) {
	dir := t.TempDir()

	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		return p
	}

	write(".cflintrc", `{"inheritParent":false,"includes":[{"code":"IMPLICIT_STRUCT_CREATION"}]}`)
	write("Base.cfc", `<cfcomponent>
	<cffunction name="init"><cfset VARIABLES._config = StructNew()><cfreturn this></cffunction>
</cfcomponent>`)
	child := write("Probe.cfc", `<cfcomponent extends="Base">
	<cffunction name="setUp">
		<cfset VARIABLES._config.dir = "x">
		<cfset VARIABLES.orphan.dir = "x">
	</cffunction>
</cfcomponent>`)
	write("snippets.cfm", `<cfset VARIABLES.snippets = {}><cfset counters = StructNew()>`)
	lib := write("lib.cfm", `<cfinclude template="snippets.cfm">
<cffunction name="save">
	<cfset VARIABLES.snippets[ARGUMENTS.id] = ARGUMENTS.html>
	<cfset counters.saved = 1>
	<cfset stray.saved = 1>
</cffunction>`)

	runner := NewNativeRunner(DefaultRegistry, "", "test")
	runner.SetResolver(WorkspaceResolver(nil, []string{dir}, []string{dir}))

	run, err := runner.Lint(context.Background(), []string{child, lib})
	if err != nil {
		t.Fatal(err)
	}

	var got []string

	for i := range run.Issues {
		for j := range run.Issues[i].Locations {
			got = append(got, run.Issues[i].Locations[j].Variable)
		}
	}

	slices.Sort(got)

	if want := []string{"orphan", "stray"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
