package lint

import (
	"context"
	"testing"

	"github.com/cfmleditor/clif/internal/lint/report"
)

func TestTagsInsideStringLiteralsAreNotLintedAsTags(t *testing.T) {
	cases := []struct {
		name string
		file string
		src  string
	}{
		{
			name: "repro_single_and_double_quoted_cfset",
			file: "repro.cfc",
			src: `<cfcomponent output="false">
	<cffunction name="tagInString" access="public" returntype="string" output="false">
		<cfset var content = '<cfquery name="q" datasource="x">SELECT 1</cfquery>' />
		<cfreturn content />
	</cffunction>
	<cffunction name="tagInDoubleQuotedString" access="public" returntype="string" output="false">
		<cfset var content = "<cfset r = 1 /><cfloop index=""i"" from=""1"" to=""2""></cfloop>" />
		<cfreturn content />
	</cffunction>
	<cffunction name="singleInDoubleAndDoubledSingle" access="public" returntype="string" output="false">
		<cfset var a = "<cfloop index='j' from='1' to='2'></cfloop><cfdump var='#x#'>" />
		<cfset var b = '<cfquery name="q2" datasource="x">SELECT ''*'' FROM t; -- c</cfquery>' />
		<cfreturn a & b />
	</cffunction>
</cfcomponent>`,
		},
		{
			name: "multiline_concatenation_and_hash_expressions",
			file: "concat.cfc",
			src: `<cfcomponent output="false">
	<cffunction name="testScannerReadsCfqueryBodies" access="public" returntype="void" output="false">
		<cfset var content = '<cffunction name="a"><cfquery name="q" datasource="x">DECLARE @a int = 1; SELECT @a</cfquery></cffunction>'
			& '<cffunction name="b"><cfquery name="q" datasource="x"><cfif y>UNION ALL</cfif> SELECT 1</cfquery></cffunction>'
			& '<cffunction name="c"><cfquery name="q" dbtype="query">SELECT 1</cfquery></cffunction>' />
		<cfset var withExpr = '<cfquery name="q3">#ListQualify(codes, "'")#</cfquery><cfquery name="q4">SELECT * FROM t;</cfquery>' />
		<cfset var withDblExpr = "<cfquery name='q5'>#foo(""a > b"")#</cfquery><cfquery name='q6'>SELECT * FROM t;</cfquery>" />
		<cfparam name="local.tpl" default='<cfquery name="q7">SELECT * FROM t;</cfquery>' />
	</cffunction>
</cfcomponent>`,
		},
		{
			name: "cfscript_block_in_tag_function",
			file: "mixed.cfc",
			src: `<cfcomponent output="false">
	<cffunction name="inCFScript" access="public" returntype="string" output="false">
		<cfscript>
			var a = '<cfquery name="q" datasource="x">SELECT * FROM users WHERE id = #url.id#; -- c</cfquery>';
			var b = "<cfdump var=""#a#"" /><cfloop index='i' from='1' to='2'></cfloop>";
			return a & b;
		</cfscript>
	</cffunction>
</cfcomponent>`,
		},
		{
			name: "pure_script_component",
			file: "script.cfc",
			src: `component {
	public string function inScript() {
		var a = '<cfquery name="q" datasource="x">SELECT * FROM users WHERE id = #url.id#; -- c</cfquery>';
		var b = "<cfdump var=""#a#"" /><cfloop index='i' from='1' to='2'></cfloop>";
		return a & b;
	}
}`,
		},
	}

	rules := []string{
		"MISSING_VAR",
		"SQL_SELECT_STAR",
		"SQL_SEMICOLON",
		"SQL_COMMENT",
		"CFQUERYPARAM_REQ",
		"AVOID_USING_CFDUMP_TAG",
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runner := NewNativeRunner(DefaultRegistry, "", "test")
			runner.SetConfigOverrides(ConfigOverrides{Includes: rules})

			run, err := runner.LintContent(context.Background(), []report.Source{{Path: tc.file, Content: []byte(tc.src)}})
			if err != nil {
				t.Fatalf("LintContent: %v", err)
			}

			if len(run.Issues) != 0 {
				t.Errorf("expected no findings for tags inside strings, got %+v", run.Issues)
			}
		})
	}
}

func TestRealCFQueryWithoutVarStillFlagsMissingVar(t *testing.T) {
	src := `<cfcomponent output="false">
	<cffunction name="realQuery" access="public" returntype="query" output="false">
		<cfset var ignored = '<cfquery name="fake" datasource="x">SELECT 1</cfquery>' />
		<cfquery name="q" datasource="x">SELECT 1</cfquery>
		<cfreturn q />
	</cffunction>
</cfcomponent>`

	issues := runNativeRuleIssues(t, "control.cfc", "MISSING_VAR", src)
	if len(issues) != 1 {
		t.Fatalf("expected 1 MISSING_VAR issue for real query, got %d: %+v", len(issues), issues)
	}

	if got := issues[0].Locations[0].Variable; got != "q" {
		t.Errorf("MISSING_VAR variable = %q, want %q", got, "q")
	}

	if got := issues[0].Locations[0].Line; got != 4 {
		t.Errorf("MISSING_VAR line = %d, want 4", got)
	}
}
