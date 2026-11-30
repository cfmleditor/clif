package lint

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestUnscopedRequestVariable: the rule reports what searchImplicitScopes=false
// breaks in a page, and only that. Each page is a case from a real audit.
func TestUnscopedRequestVariable(t *testing.T) {
	dir := t.TempDir()

	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		return p
	}

	write(".cflintrc", `{"inheritParent":false,"includes":[{"code":"UNSCOPED_REQUEST_VARIABLE"}]}`)
	write("links.cfm", `<a href="notice.cfm?msg=Saved&amp;id=1">x</a><form action="edit.cfm" method="post"><input name="title"></form>`)

	pages := map[string]string{
		// A post-back: the batch is written only in a branch, so the read
		// below falls back on the cfparam's default, not FORM.batch_id.
		"postback.cfm": `<cfparam name="FORM.batch_id" default="">
<cfparam name="batch_id" default="">
<cfif NOT len(FORM.batch_id)><cfset batch_id = "new"></cfif>
<cfoutput>#batch_id#</cfoutput>`,
		// Set by a tag before every read, in the same branch: safe.
		"locked.cfm": `<cfparam name="locked" default="true">
<cfif StructKeyExists(URL,"locked") AND URL.locked><cfset x = 1></cfif>
<cfif true><cfset locked = false><cfif locked>y</cfif></cfif>`,
		// A link sends msg; the page reads it through an unscoped cfparam.
		"notice.cfm": `<cfparam name="msg" default=""><cfoutput>#msg#</cfoutput><cfif isDefined("id")>z</cfif>`,
		// A form posts title, read with no cfparam at all.
		"edit.cfm": `<cfoutput>#title#</cfoutput>`,
		// The default already takes the URL value: safe.
		"popup.cfm": `<cfparam name="mode" default="#URL.mode#"><cfoutput>#mode#</cfoutput>`,
		// Every branch of the chain sets back, so the read after it is safe;
		// only one branch sets title2, so the posted value is read otherwise.
		"chain.cfm": `<cfif URL.a EQ 1><cfset back = "x.cfm"><cfelseif URL.a EQ 2><cfset back = "y.cfm"><cfelse><cfset back = URL.back></cfif>
<cfif FORM.b><cfset title2 = "T"></cfif>
<cfoutput>#back# #title2#</cfoutput><cfif isDefined("FORM.title2")>z</cfif>`,
		// A custom tag's attributes are read wherever the tag stands.
		"tagattr.cfm": `<cfimport prefix="ui" taglib="ui"><cfparam name="FORM.batch" default="">
<cfparam name="batch" default=""><cfif NOT len(FORM.batch)><cfset batch = "n"></cfif>
<ui:hidden value="#batch#">`,
		// A CGI variable read unscoped.
		"ip.cfm": `<cfoutput>#remote_addr#</cfoutput>`,
		// Nothing sends heading: a page default, safe.
		"plain.cfm": `<cfparam name="heading" default="x"><cfoutput>#heading#</cfoutput>`,
	}

	var files []string
	for name, src := range pages {
		files = append(files, write(name, src))
	}

	runner := NewNativeRunner(DefaultRegistry, "", "test")
	runner.SetResolver(WorkspaceResolver(nil, []string{dir}))

	run, err := runner.Lint(context.Background(), files)
	if err != nil {
		t.Fatal(err)
	}

	var got []string

	for i := range run.Issues {
		for j := range run.Issues[i].Locations {
			loc := run.Issues[i].Locations[j]
			got = append(got, filepath.Base(loc.File)+":"+loc.Variable)
		}
	}

	slices.Sort(got)

	want := []string{"chain.cfm:title2", "edit.cfm:title", "ip.cfm:remote_addr", "notice.cfm:id", "notice.cfm:msg", "postback.cfm:batch_id", "tagattr.cfm:batch"}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
