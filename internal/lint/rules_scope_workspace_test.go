package lint

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestImplicitScopeSeesWorkspaceWrites: in a template, a name is established
// by a custom tag setting caller.x, by a template it includes, and by a
// template that includes it. Each runs in the same variables scope, so none
// of those reads is implicit; a name nothing sets still is.
func TestImplicitScopeSeesWorkspaceWrites(t *testing.T) {
	dir := t.TempDir()

	write := func(name, content string) string {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		return p
	}

	write(".cflintrc", `{"inheritParent":false,"includes":[{"code":"IMPLICIT_SCOPE"}]}`)
	write("tags/perms.cfm", `<cfset caller.perms = "V"><cfscript>caller["docx"] = 1;</cfscript><cfparam name="caller.mode" default="a">`)
	write("setter.cfm", `<cfset caller.fromCfUnderscore = 1>`)
	write("setup.cfm", `<cfset allowList = {a = 1}>`)
	page := write("page.cfm", `<cfimport prefix="t" taglib="tags">
<cfset useEarly = perms>
<t:perms>
<cf_setter>
<cfset useA = perms & docx & mode & fromCfUnderscore>
<cfinclude template="setup.cfm">
<cfset useB = allowList & neverSet>`)
	write("host.cfm", `<cfset gendersStruct = {}><cfinclude template="part.cfm">`)
	part := write("part.cfm", `<cfoutput>#gendersStruct# #alsoNeverSet#</cfoutput>`)

	runner := NewNativeRunner(DefaultRegistry, "", "test")
	runner.SetResolver(WorkspaceResolver(nil, []string{dir}, []string{dir}))

	run, err := runner.Lint(context.Background(), []string{page, part})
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

	// perms is read before the tag that sets it; the rest are set by nothing.
	if want := []string{"alsoNeverSet", "neverSet", "perms"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
