package lint

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// unscopedFindings runs the four rules on src, and gives each finding as
// `line:what it should be written as`, by rule.
func unscopedFindings(t *testing.T, file, src string) string {
	t.Helper()

	var out []string

	for _, code := range []string{unscopedArgument, unscopedVariable, unscopedColumn, unscopedLocal} {
		issues := runNativeRuleIssues(t, file, code, src)
		for i := range issues {
			for j := range issues[i].Locations {
				l := &issues[i].Locations[j]
				_, write, _ := strings.Cut(l.Message, ": write ")
				out = append(out, fmt.Sprintf("%d:%s", l.Line, strings.TrimSuffix(write, ".")))
			}
		}
	}

	return strings.Join(out, " ")
}

func TestUnscopedRules(t *testing.T) {
	script := func(body string) string {
		return "component accessors=true {\nproperty name=\"dao\";\nvariables.flag = 1;\nfunction help() {}\nfunction f( title, n ) {\n" + body + "\n}\n}"
	}

	tag := func(body string) string {
		return "<cfcomponent>\n<cfproperty name=\"dao\">\n<cffunction name=\"f\">\n<cfargument name=\"title\">\n" + body + "\n</cffunction>\n</cfcomponent>"
	}

	for name, c := range map[string]struct{ file, src, want string }{
		"arguments":                   {"A.cfc", script("h( title );\ntitle.len();\nx = \"#n#\";"), "6:arguments.title 8:arguments.n"},
		"arguments with their scope":  {"A.cfc", script("h( arguments.title, x.title, title=1, { title: 1 } );"), ""},
		"an argument written":         {"A.cfc", script("title = 1;"), "6:arguments.title"},
		"an argument and a local":     {"A.cfc", script("var title = 1;\nh( title );"), ""},
		"component variables":         {"A.cfc", script("dao.save();\nh( flag );\nflag = 2;\nvariables.dao.x();"), "6:variables.dao 7:variables.flag"},
		"one only written":            {"A.cfc", script("flag = 2;"), "6:variables.flag"},
		"a function passed on":        {"A.cfc", script("variables.help = help;\nh( help );"), ""},
		"locals":                      {"A.cfc", script("var a = 1;\nlocal.b = 2;\nh( a, b );\na = 3;"), "8:local.a 8:local.b"},
		"a local named as a property": {"A.cfc", script("var dao = 1;\nh( dao );"), "7:local.dao"},
		"a caught exception":          {"A.cfc", script("try {} catch ( any dao ) { h( dao ); }"), ""},
		"a closure's":                 {"A.cfc", script("h( function( title ) { return title & n; } );"), ""},
		"a name nothing sets":         {"A.cfc", script("h( other );"), ""},
		"localmode modern":            {"A.cfc", strings.Replace(script("flag = 2;\nh( flag );"), "n ) {", "n ) localmode=\"modern\" {", 1), ""},

		"tag expressions":    {"A.cfc", tag("<cfif title>a</cfif>\n<cfreturn dao>"), "5:arguments.title 6:variables.dao"},
		"tag output":         {"A.cfc", tag("<cfoutput>#title#</cfoutput>\n<cfset x = title>"), "5:arguments.title"},
		"a loop's condition": {"A.cfc", tag("<cfloop condition=\"title lt 3 and #dao.x()#\"></cfloop>"), "5:arguments.title 5:variables.dao"},
		"a loop's in script": {"A.cfc", script("loop condition=\"title lt n\" {}"), "6:arguments.title 6:arguments.n"},
		"text not output":    {"A.cfc", tag("#title#"), ""},
		"a tag attribute":    {"A.cfc", tag("<cfloop list=\"#title#\" index=\"local.i\">#i#</cfloop>"), "5:arguments.title"},
		"a query's body":     {"A.cfc", tag("<cfquery name=\"local.q\">select 1 where a = #title#</cfquery>\n<!--- #dao# --->"), "5:arguments.title"},
		"two functions":      {"A.cfc", tag("<cfreturn title>\n</cffunction>\n<cffunction name=\"g\">\n<cfreturn title>"), "5:arguments.title"},

		"known columns": {"p.cfm", "<cfquery name=\"rs\">select id, name as n from t</cfquery>\n<cfoutput query=\"rs\">#id# #n# #name# #rs.id# #currentRow#</cfoutput>\n<cfoutput>#id#</cfoutput>", "2:rs.id 2:rs.n 2:rs.currentRow"},
		"unknown columns": {
			"p.cfm",
			"<cfset a = 1>\n<cfloop query=\"local.rs\"><cfset a = id><cfif id eq a and obj.x and arr[ 1 ]></cfif>#x#</cfloop>",
			"2:local.rs.id",
		},
		"the query itself":       {"p.cfm", "<cfoutput query=\"rs\">#querySlice( rs, 1 )#</cfoutput>", ""},
		"a computed query":       {"p.cfm", "<cfoutput query=\"#get( 'x' )#\">#id#</cfoutput>", ""},
		"the innermost query":    {"p.cfm", "<cfloop query=\"a\"><cfloop query=\"b\"><cfset x = id></cfloop></cfloop>", "1:b.id"},
		"the loop's query in it": {"p.cfm", "<cfquery name=\"rs\">select 1</cfquery>\n<cfoutput query=\"rs\">#rs.id#</cfoutput>#rs.id#<cfif rs.id>", "2:variables.rs"},
		"a function's column":    {"A.cfc", tag("<cfloop query=\"title\">\n<cfset w = 1>\n<cfset v = w & id & dao>\n</cfloop>"), "7:title.id"},

		"writes in a query loop": {
			"A.cfc",
			tag("<cfquery name=\"variables.q\">select dao from t</cfquery>\n<cfloop query=\"variables.q\"><cfset dao = 1></cfloop>\n<cfloop query=\"variables.z\"><cfset dao = f><cfset dao = 1></cfloop>"),
			"7:variables.dao",
		},
		"a local only written": {"A.cfc", script("var a = 1;\na = 2;"), ""},
		"a component's body": {
			"A.cfc",
			"component extends=\"dao\" flag=\"1\" {\nproperty name=\"dao\" flag=\"a\";\nflag = 1;\nvariables.y = 2;\nz = y;\nfunction f( a=dao, flag ) {}\nif ( flag ) { this.b = [ flag ]; }\n}",
			"3:variables.flag 5:variables.z 5:variables.y",
		},
		"a static block":                     {"A.cfc", "component {\nstatic { flag = 1; if ( flag ) { x = 1; } flag = 2; }\nflag = 3;\nstatic.y = 1;\ny = 2;\n}", "3:variables.flag 5:variables.y"},
		"an argument the function adds":      {"A.cfc", script("arguments.extra = 1;\nh( extra );"), "7:arguments.extra"},
		"a property first in cfscript":       {"A.cfc", "<cfcomponent><cfscript>\nproperty name=\"id\" type=\"a\";\n</cfscript></cfcomponent>", ""},
		"a tag component's body":             {"A.cfc", "<cfcomponent>\n<cfset flag = 1>\n<cfif flag>x</cfif>\n</cfcomponent>", "2:variables.flag"},
		"a function's own names in the page": {"p.cfm", "<cfset a = 1>\n<cfscript>\nfunction f() { var a = 2; }\n</cfscript>\n<cfoutput>#a#</cfoutput>", "5:variables.a"},
		"page variables":                     {"p.cfm", "<cfset a = 1>\n<cfif a>x</cfif>\n<cfoutput>#a# #b#</cfoutput>", "2:variables.a"},
		"a page's functions": {
			"p.cfm",
			"<cfset a = 1>\n<cffunction name=\"f\"><cfargument name=\"b\">\n<cfset c = 1><cfreturn a & b>\n</cffunction>\n<cfoutput>#b# #c#</cfoutput>",
			"3:arguments.b 3:variables.a",
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := unscopedFindings(t, c.file, c.src); got != c.want {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
		})
	}
}

// A component has the properties and variables of those it extends, and their
// functions are none.
func TestUnscopedVariableKnowsTheParents(t *testing.T) {
	dir := t.TempDir()

	for name, text := range map[string]string{
		".cflintrc": `{"inheritParent":false,"includes":[{"code":"UNSCOPED_VARIABLE"}]}`,
		"Root.cfc":  `component { property name="dao"; variables.log = 1; }`,
		"Base.cfc":  `component extends="Root" { function init() { variables.cfg = {}; variables.help(); } function help() {} }`,
		"Kid.cfc":   "component extends=\"Base\" { function f( log ) {\ndao.save();\nh( cfg, log, help, other );\n} }",
		"Loop.cfc":  `component extends="Loop" { function f() { h( dao ); } }`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	runner := NewNativeRunner(DefaultRegistry, "", "test")
	runner.SetResolver(WorkspaceResolver(nil, []string{dir}, []string{dir}))

	run, err := runner.Lint(t.Context(), []string{filepath.Join(dir, "Kid.cfc"), filepath.Join(dir, "Loop.cfc")})
	if err != nil {
		t.Fatal(err)
	}

	var got []string

	for i := range run.Issues {
		for j := range run.Issues[i].Locations {
			got = append(got, run.Issues[i].Locations[j].Variable)
		}
	}

	if want := []string{"dao", "cfg"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// They are in no run whose config does not name them.
func TestUnscopedRulesAreOptIn(t *testing.T) {
	for _, r := range DefaultRegistry.Rules() {
		if strings.HasPrefix(r.Code, "UNSCOPED_") && r.OptIn == (r.Code == "UNSCOPED_REQUEST_VARIABLE") {
			t.Errorf("%s: OptIn = %v", r.Code, r.OptIn)
		}
	}
}

// IMPLICIT_SCOPE knows the names a component gets from its body, the component
// it extends and a template it includes.
func TestImplicitScopeKnowsWhatAComponentIsGiven(t *testing.T) {
	dir := t.TempDir()

	for name, text := range map[string]string{
		".cflintrc": `{"inheritParent":false,"includes":[{"code":"IMPLICIT_SCOPE"}]}`,
		"Base.cfc":  `component { property name="dao"; cfg = {}; }`,
		"extra.cfm": `<cfset helper = 1>`,
		"Kid.cfc": `<cfcomponent extends="Base"><cfset own = 1><cfinclude template="extra.cfm">
<cffunction name="f"><cfreturn [ dao, cfg, own, helper, gone ]></cffunction></cfcomponent>`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	runner := NewNativeRunner(DefaultRegistry, "", "test")
	runner.SetResolver(WorkspaceResolver(nil, []string{dir}, []string{dir}))

	run, err := runner.Lint(t.Context(), []string{filepath.Join(dir, "Kid.cfc")})
	if err != nil {
		t.Fatal(err)
	}

	var got []string

	for i := range run.Issues {
		for j := range run.Issues[i].Locations {
			got = append(got, run.Issues[i].Locations[j].Variable)
		}
	}

	if want := []string{"gone"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
