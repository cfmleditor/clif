package lint

import (
	"context"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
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
	write("links.cfm", `<a href="notice.cfm?msg=Saved&amp;id=1">x</a><form action="edit.cfm" method="post"><input name="title"></form>
<form action="controls.cfm" method="post"><ui:nextfocus id="skipStudent"><ui:hidden id="keep"></form>`)

	if err := os.MkdirAll(filepath.Join(dir, "ui"), 0o750); err != nil {
		t.Fatal(err)
	}

	write("ui/hidden.cfm", `<cfparam name="attributes.id"><cfparam name="attributes.fieldName" type="string" default="#attributes.id#"><input type="hidden" name="#attributes.fieldName#">`)
	write("ui/nextfocus.cfm", `<cfparam name="attributes.id"><input type="button" id="#attributes.id#">`)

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
		// Only the hidden control submits its id; the focus button submits nothing.
		"controls.cfm": `<cfparam name="skipStudent" default="true"><cfparam name="keep" default=""><cfoutput>#skipStudent# #keep#</cfoutput>`,
		// A switch with a default case assigns on every path.
		"switch.cfm": `<cfswitch expression="#FORM.sortBy#"><cfcase value="a"><cfset sortBy = "a"></cfcase><cfdefaultcase><cfset sortBy = "b"></cfdefaultcase></cfswitch><cfoutput>#sortBy#</cfoutput>`,
		// A loop over a literal list sets each name through VARIABLES[i].
		"looped.cfm": `<cfif URL.mode EQ 1></cfif><cfloop list="mode,heading" index="i"><cfset VARIABLES[i] = ATTRIBUTES.cfg[i]></cfloop><cfoutput>#mode#</cfoutput>`,
		// A commented-out attribute is not code.
		"commented.cfm": `<cfimport prefix="ui" taglib="ui"><cfif FORM.ghost></cfif><ui:hidden id="a" <!--- value="#ghost#" --->>`,
		// A value seeded from the request scope, however guarded, is handled.
		"seeded.cfm": `<cfif NOT StructKeyExists(VARIABLES,"q")><cfif StructKeyExists(FORM,"q")><cfset q = FORM.q></cfif></cfif><cfoutput>#q#</cfoutput>`,
		// A query loop's columns are its own, whatever the request sends.
		"qloop.cfm": `<cfif FORM.sub_code></cfif><cfquery name="q">select s.sub_code from t s</cfquery><cfloop query="q"><cfoutput>#sub_code#</cfoutput></cfloop>`,
		// A query whose SELECT list can be read supplies only those columns:
		// stud_code inside its loop is still the posted value.
		"qcols.cfm": `<cfif FORM.stud_code OR FORM.sub_code OR FORM.yr></cfif><cfquery name="subs">SELECT DISTINCT st.sub_code, s.year_grp AS yr FROM t st WHERE x = <cfqueryparam value="1"></cfquery><cfoutput query="subs">#sub_code# #yr# #stud_code#</cfoutput>`,
		// A query it cannot read may hold any column.
		"qstar.cfm": `<cfif FORM.anyname></cfif><cfquery name="q">select * from t</cfquery><cfoutput query="q">#anyname#</cfoutput>`,
		// A write through the variables scope sets the name read unscoped.
		"scopedwrite.cfm": `<cfparam name="URL.ttdate" default=""><cfif URL.x><cfexit></cfif><cfset VARIABLES.ttdate = CreateDate(URL.ttdate)><cfoutput>#ttdate#</cfoutput>`,
		// So does a computed key the page assigns a literal.
		"keyed.cfm": `<cfif FORM.prdNo></cfif><cfset outer = "prdNo"><cfloop from="1" to="3" index="oe"><cfset VARIABLES[outer] = oe><cfoutput>#prdNo#</cfoutput></cfloop>`,
		// And a loop over a list held in a variable the page sets.
		"listvar.cfm": `<cfif FORM.surname></cfif><cfset fields = "surname,given"><cfloop list="#fields#" index="k"><cfset VARIABLES[k] = ""></cfloop><cfoutput>#surname#</cfoutput>`,
		// A function's own var local or argument is never the request value.
		"funclocal.cfm": `<cfif FORM.keystoreFile></cfif><cffunction name="f"><cfargument name="mode"><cfset var keystoreFile = 1><cftry><cfset x.load( keystoreFile, mode )><cfcatch></cfcatch></cftry></cffunction><cfif URL.mode></cfif>`,
		// A write inside a function runs only when it is called.
		"funcwrite.cfm": `<cfif FORM.zed></cfif><cffunction name="f"><cfset VARIABLES.zed = 1></cffunction><cfoutput>#zed#</cfoutput>`,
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
	runner.SetResolver(WorkspaceResolver(nil, []string{dir}, []string{dir}))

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

	want := []string{"chain.cfm:title2", "controls.cfm:keep", "edit.cfm:title", "funcwrite.cfm:zed", "ip.cfm:remote_addr", "notice.cfm:id", "notice.cfm:msg", "postback.cfm:batch_id", "qcols.cfm:stud_code", "tagattr.cfm:batch"}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestPageLinksMatchesTheRegexpItReplaced holds pageLinks to the regular
// expression it replaced, match for match, on hand-picked links and on random
// text built from the characters that decide a match.
func TestPageLinksMatchesTheRegexpItReplaced(t *testing.T) {
	re := regexp.MustCompile(`(?i)([\w\-]+\.cfm)\?([^"'\s<>]*)`)

	check := func(s string) {
		t.Helper()

		var want, got [][2]string

		for _, m := range re.FindAllStringSubmatch(s, -1) {
			want = append(want, [2]string{m[1], m[2]})
		}

		for page, query := range pageLinks(s) {
			got = append(got, [2]string{page, query})
		}

		if !slices.Equal(want, got) {
			t.Fatalf("pageLinks(%q) = %q, the regexp found %q", s, got, want)
		}
	}

	for _, s := range []string{
		``,
		`<a href="edit.cfm?id=1&amp;mode=2">`,
		`location("../sub/my-page.CFM?a=1 b.cfm?c=2")`,
		`x.cfm?a.cfm?b`,
		`/.cfm?x .cfm? a.cfm?`,
		`ab.cfm?q=<b>`,
		`é.cfm?x=1 \xff.cfm?y`,
		`page.cfm?x=1'next.cfm?y=2"`,
		`a.cfm.cfm?z`,
	} {
		check(s)
	}

	alphabet := []string{"a", "Z", "_", "-", "1", ".", "cfm", "CFM", "?", "=", "&", " ", "\t", "\"", "'", "<", ">", "/", "é", "\xff", "\v"}
	rng := rand.New(rand.NewPCG(1, 2))

	for range 20000 {
		var b strings.Builder
		for range rng.IntN(24) {
			b.WriteString(alphabet[rng.IntN(len(alphabet))])
		}

		check(b.String())
	}
}
