package lint

import (
	"strings"
	"testing"
)

func TestRecordCatchIdentDoesNotSuppressNotExpr(t *testing.T) {
	t.Parallel()

	src := `component {
	function run() {
		if (not flag) {
			flag = true;
		}
	}
}`

	issues := runNativeRuleIssues(t, "test.cfc", "MISSING_VAR", src)
	if len(issues) == 0 {
		t.Fatalf("expected MISSING_VAR for flag after `if (not flag)`, got 0 issues")
	}
}

func TestScriptParameterLintOffsetsExactColumn(t *testing.T) {
	t.Parallel()

	src := "component {\n\tfunction run(unusedArg) {\n\t\treturn 1;\n\t}\n}\n"

	issues := runNativeRuleIssues(t, "test.cfc", "UNUSED_METHOD_ARGUMENT", src)
	if len(issues) != 1 {
		t.Fatalf("expected 1 UNUSED_METHOD_ARGUMENT issue, got %d: %+v", len(issues), issues)
	}

	line := strings.Split(src, "\n")[1]

	wantCol := strings.Index(line, "unusedArg") + 1
	if len(issues[0].Locations) == 0 || issues[0].Locations[0].Column != wantCol {
		t.Fatalf("expected column %d for unusedArg, got %+v", wantCol, issues[0].Locations)
	}
}

func TestUnusedLocalOutputAttrsEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("dotted local.out.html does not create bogus local", func(t *testing.T) {
		t.Parallel()

		src := `<cfcomponent>
	<cffunction name="render">
		<cfset var out = {} />
		<cfsavecontent variable="local.out.html">hi</cfsavecontent>
		<cfreturn out />
	</cffunction>
</cfcomponent>`

		issues := runNativeRuleIssues(t, "test.cfc", "UNUSED_LOCAL_VARIABLE", src)
		if len(issues) != 0 {
			t.Fatalf("expected 0 issues, got %+v", issues)
		}
	})

	t.Run("dotted out.html marks local out used", func(t *testing.T) {
		t.Parallel()

		src := `<cfcomponent>
	<cffunction name="render">
		<cfset var out = {} />
		<cfsavecontent variable="out.html">hi</cfsavecontent>
		<cfreturn 1 />
	</cffunction>
</cfcomponent>`

		issues := runNativeRuleIssues(t, "test.cfc", "UNUSED_LOCAL_VARIABLE", src)
		if len(issues) != 0 {
			t.Fatalf("expected 0 issues, got %+v", issues)
		}
	})

	t.Run("bare cfhttp result marks local used", func(t *testing.T) {
		t.Parallel()

		src := `component {
	function fetch() {
		var res = "";
		cfhttp(url="https://example.com", result="res");
		return 1;
	}
}`

		issues := runNativeRuleIssues(t, "test.cfc", "UNUSED_LOCAL_VARIABLE", src)
		if len(issues) != 0 {
			t.Fatalf("expected 0 issues, got %+v", issues)
		}
	})

	t.Run("statement-form script tag declares unused local", func(t *testing.T) {
		t.Parallel()

		src := `component {
	function fetch() {
		http url="https://example.com" result="local.res";
		return 1;
	}
}`

		issues := runNativeRuleIssues(t, "test.cfc", "UNUSED_LOCAL_VARIABLE", src)
		if len(issues) != 1 || len(issues[0].Locations) == 0 || issues[0].Locations[0].Variable != "res" {
			t.Fatalf("expected 1 UNUSED_LOCAL_VARIABLE for res, got %+v", issues)
		}
	})
}

func TestUnusedPrivateMethodSeesScriptLoopCondition(t *testing.T) {
	t.Parallel()

	src := `component {
	private boolean function hasMore() {
		return false;
	}
	public void function run() {
		loop condition="hasMore()" {
			break;
		}
	}
}`

	issues := runNativeRuleIssues(t, "test.cfc", "UNUSED_PRIVATE_METHOD", src)
	if len(issues) != 0 {
		t.Fatalf("expected 0 UNUSED_PRIVATE_METHOD issues when called in loop condition, got %+v", issues)
	}
}
