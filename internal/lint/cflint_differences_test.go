package lint

import (
	"slices"
	"testing"
)

// What the comparison with CFLint on MasaCMS, Wheels and ContentBox found.
func TestDifferencesFromCFLintOnRealProjects(t *testing.T) {
	fn := func(body string) string {
		return "<cfcomponent>\n<cffunction name=\"t\">\n<cfargument name=\"status\">\n" + body + "\n</cffunction>\n</cfcomponent>\n"
	}
	script := func(body string) string {
		return "component {\nfunction t() {\n" + body + "\n}\n}\n"
	}

	cases := []struct {
		name, path, rule, src string
		want                  []string
	}{
		{"a # in a comment", "a.cfc", "UNUSED_METHOD_ARGUMENT", fn(`<!--- http://x/y#Abc ---><cfswitch expression="#arguments.status#"></cfswitch>`), nil},
		{"a # in a link", "a.cfc", "UNUSED_METHOD_ARGUMENT", fn(`<a href="#top">x</a><cfoutput>#arguments.status#</cfoutput>`), nil},
		{"a use in a comment", "a.cfc", "UNUSED_METHOD_ARGUMENT", fn(`<!--- #arguments.status# --->`), []string{"status"}},
		{"include", "a.cfc", "MISSING_VAR", script(`include template="x.cfm" runonce=true;`), nil},
		{"zipparam", "a.cfc", "MISSING_VAR", script(`zip action="zip" file="x" { zipparam content="c" entrypath="p"; }`), nil},
		{"mailparam", "a.cfc", "MISSING_VAR", script(`mail to="a" { mailparam name="h" value="v"; }`), nil},
		{"admin", "a.cfc", "MISSING_VAR", script(`admin action="x" password="p" returnvariable="local.r";`), nil},
		{"httpparam after if and else", "a.cfc", "MISSING_VAR", script(`http url="x" { if (a) httpparam name="b" value="c"; else httpparam name="d" value="e"; }`), nil},
		{"a dynamic name", "a.cfc", "UNUSED_LOCAL_VARIABLE", script(`cfhttp(url="x", result="local.r#i#"); cfhttp(url="x", result="local.s");`), []string{"s"}},
		{"no semicolon", "a.cfc", "MISSING_VAR", script("var x = table\nn = 1"), []string{"n"}},
		{"execute", "a.cfc", "MISSING_VAR", script(`execute name="ls" variable="out" errorVariable="err";`), []string{"out", "err"}},
		{"cfzip", "a.cfc", "MISSING_VAR", script(`cfzip(action="read", file="x", variable="body");`), []string{"body"}},
		{"a write in a query loop", "a.cfc", "MISSING_VAR", fn(`<cfquery name="local.q">select a from t <cfset n = 1></cfquery><cfloop query="local.q"><cfset n = 1></cfloop>`), []string{"n"}},
		{"only in the loop", "a.cfc", "MISSING_VAR", fn(`<cfloop query="local.q"><cfset n = 1></cfloop>`), []string{"n"}},
		{"a column of the query", "a.cfc", "MISSING_VAR", fn(`<cfquery name="local.q">select a from t</cfquery><cfloop query="local.q"><cfset A = 1></cfloop>`), nil},
		{"queryNew in cfparam", "a.cfm", "QUERYNEW_DATATYPE", `<cfparam name="x" default="#queryNew('a')#">`, []string{"queryNew"}},
		{"queryNew in cfif", "a.cfm", "QUERYNEW_DATATYPE", `<cfif #queryNew('a').recordcount#></cfif>`, []string{"queryNew"}},
		{"queryNew in output", "a.cfm", "QUERYNEW_DATATYPE", `<cfoutput>#queryNew('a').recordcount#</cfoutput>`, []string{"queryNew"}},
		{"queryNew with types", "a.cfm", "QUERYNEW_DATATYPE", `<cfparam name="x" default="#queryNew('a','varchar')#">`, nil},
		{"queryNew in a comment", "a.cfm", "QUERYNEW_DATATYPE", `<!--- #queryNew('a')# --->`, nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, iss := range runNativeRuleIssues(t, tc.path, tc.rule, tc.src) {
				got = append(got, iss.Locations[0].Variable)
			}

			if !slices.Equal(got, tc.want) {
				t.Errorf("%s = %v, want %v", tc.rule, got, tc.want)
			}
		})
	}
}
