package lint

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/lint/report"
)

func islandFindings(t *testing.T, path, src string, codes ...string) []string {
	t.Helper()

	src = strings.ReplaceAll(src, "~~~", "```")

	run, err := NewNativeRunner(DefaultRegistry, "", "").LintContent(context.Background(), []report.Source{{Path: path, Content: []byte(src)}})
	if err != nil {
		t.Fatal(err)
	}

	var got []string

	for i := range run.Issues {
		if iss := &run.Issues[i]; slices.Contains(codes, iss.ID) {
			loc := report.FirstLocation(&iss.Issue)
			got = append(got, fmt.Sprintf("%d %s %s", loc.Line, iss.ID, loc.Variable))
		}
	}

	slices.Sort(got)

	return got
}

// TestATagIslandIsReadAsTags: the text, SQL and markup in a script function's
// tag island are no code, and its tags are.
func TestATagIslandIsReadAsTags(t *testing.T) {
	src := `component {
	function show( required numeric total ) {
		var svc = new Svc();
		~~~
		<cfquery name="local.found" datasource="x">
			select first, name from users where first = <cfqueryparam value="#arguments.total#">
		</cfquery>
		<cfset var amount = svc.get( 2 )>
		<cfset undeclared = 1>
		<div class="a">don't { stop and go or stay</div>
		<cfif amount gt 1><p>(it's</p></cfif>
		~~~
		return local.found;
	}
	function rows( required numeric total ) {
		query name="local.res" {
			~~~
			select first, name from users where first = #arguments.total# or it's = 3
			~~~
		}
		return local.res;
	}
}`

	got := islandFindings(t, "Test.cfc", src, "MISSING_VAR", "IMPLICIT_SCOPE", "ARG_VAR_MIXED", "UNUSED_LOCAL_VARIABLE", "UNUSED_METHOD_ARGUMENT", "VAR_TOO_SHORT")
	if want := []string{"9 MISSING_VAR undeclared"}; !slices.Equal(got, want) {
		t.Errorf("findings %q, want %q", got, want)
	}
}

// TestAnIslandsTagsCountInItsFunction: what the rules for one function count
// and look for in a <cffunction>, they do in a script function's island.
func TestAnIslandsTagsCountInItsFunction(t *testing.T) {
	src := `component {
	function show() {
		~~~
		<cfset local.rows[ 1 ] = "same">
		<cfset local.b = "same"><cfset local.c = "same"><cfset local.d = "same">
		<cfset request.user.name = 1>
		~~~
		return local;
	}
}`

	got := islandFindings(t, "Test.cfc", src, "LOCAL_LITERAL_VALUE_USED_TOO_OFTEN", "GLOBAL_VAR")
	if len(got) != 2 {
		t.Errorf("findings %q, want the literal's and the request variable's", got)
	}

	// Words in the text are no branches; tags are.
	text := "component {\n\tfunction show() {\n\t\t~~~\n" + strings.Repeat("this and that or if for case\n", 20) + "~~~\n\t}\n}"
	if got := islandFindings(t, "Test.cfc", text, "FUNCTION_TOO_COMPLEX"); len(got) != 0 {
		t.Errorf("text counted as branches: %q", got)
	}

	tags := "component {\n\tfunction show() {\n\t\t~~~\n" + strings.Repeat("<cfif 1></cfif>\n", 40) + "~~~\n\t}\n}"
	if got := islandFindings(t, "Test.cfc", tags, "FUNCTION_TOO_COMPLEX"); len(got) != 1 {
		t.Errorf("tags not counted as branches: %q", got)
	}
}

// TestATemplatesQueryTextIsNoCode: the same in a template's own script.
func TestATemplatesQueryTextIsNoCode(t *testing.T) {
	src := `<cfscript>
total = 1;
query name="res" {
	~~~
	select first, name from users where first = #total# or it's = 3
	~~~
}
writeDump( res );
</cfscript>`

	if got := islandFindings(t, "test.cfm", src, "IMPLICIT_SCOPE", "VAR_TOO_SHORT", "MISSING_SEMI", "SQL_SELECT_STAR"); len(got) != 0 {
		t.Errorf("findings %q, want none", got)
	}

	if got := islandFindings(t, "test.cfm", strings.Replace(src, "first, name", "*", 1), "SQL_SELECT_STAR"); len(got) != 1 {
		t.Errorf("the query's SQL is not read: %q", got)
	}

	if got := islandFindings(t, "test.cfm", src, "CFQUERYPARAM_REQ"); len(got) != 1 {
		t.Errorf("the variable in the SQL is not reported: %q", got)
	}

	src = strings.Replace(src, "name=", `dbtype="query" name=`, 1)
	if got := islandFindings(t, "test.cfm", src, "CFQUERYPARAM_REQ"); len(got) != 0 {
		t.Errorf("a query of queries takes no parameters: %q", got)
	}
}

// TestAQueryOfQueriesReadsItsTables: a local that only a query of queries reads
// is used, and one that other SQL names is not.
func TestAQueryOfQueriesReadsItsTables(t *testing.T) {
	tag := `<cfcomponent><cffunction name="x">
<cfset var rows = 1><cfset var more = 1><cfset var column = 1>
<cfquery name="res" DBTYPE>select column from rows inner join local.more on 1 = 1</cfquery>
</cffunction></cfcomponent>`
	call := `component { function x() {
var rows = 1; var more = 1; var column = 1;
return queryExecute( "select column from rows, [more] where 1 = 1", {}, { DBTYPE } );
} }`
	statement := `component { function x() {
var rows = 1; var more = 1; var column = 1;
query name="res" DBTYPE { ~~~select column from (select * from rows) a join more~~~ }
} }`

	for name, src := range map[string]string{"tag": tag, "call": call, "statement": statement} {
		for dbtype, want := range map[string][]string{
			`dbtype="query"`: {"2 UNUSED_LOCAL_VARIABLE column"},
			`dbtype="hql"`:   {"2 UNUSED_LOCAL_VARIABLE column", "2 UNUSED_LOCAL_VARIABLE more", "2 UNUSED_LOCAL_VARIABLE rows"},
		} {
			got := islandFindings(t, "Test.cfc", strings.Replace(src, "DBTYPE", dbtype, 1), "UNUSED_LOCAL_VARIABLE")
			if !slices.Equal(got, want) {
				t.Errorf("%s, %s: %q, want %q", name, dbtype, got, want)
			}
		}
	}
}
