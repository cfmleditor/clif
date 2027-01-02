package lint

import (
	"strings"
	"testing"
)

func TestRound5_CFMScopeCachedResultImmutableAcrossRules(t *testing.T) {
	t.Parallel()

	src := `<cfset x = 1>
<cfquery name="q">
	SELECT * FROM users WHERE id = #url.id# AND name = #y#
</cfquery>
<cfoutput>#x#</cfoutput>
`

	fc := &FileContext{Path: "page.cfm", Content: []byte(src)}
	defer fc.Close()

	base := analyzeCFMScope(fc)
	origWrites := len(base.bareWrites)
	origReads := len(base.bareReads)

	// Running findUnscopedUses (which calls readQueryBodies) must not mutate fc.cfmScope.
	_ = findUnscopedUses(fc)

	if len(base.bareWrites) != origWrites || len(base.bareReads) != origReads {
		t.Fatalf("fc.cfmScope mutated in place: writes %d->%d, reads %d->%d",
			origWrites, len(base.bareWrites), origReads, len(base.bareReads))
	}
}

func TestRound5_MetricsComplexityAndStructLiteralAfterQuestion(t *testing.T) {
	t.Parallel()

	src := `component {
		function complex(a, b, c) {
			var r = a && b || c ? { unquotedKey: 1 } : { otherKey: 2 };
			return r;
		}
	}`

	fc := &FileContext{Path: "Test.cfc", Content: []byte(src)}
	defer fc.Close()

	spans := fc.ParseResult().FunctionSpans()
	if len(spans) != 1 {
		t.Fatalf("expected 1 function span, got %d", len(spans))
	}

	got := computeFunctionComplexity(codeOf(&spans[0], spans[0].BodyText(fc.Text()), 0))
	// Base 1 + && (1) + || (1) + ? (1) = 4.
	if got != 4 {
		t.Fatalf("computeFunctionComplexity = %d, want 4", got)
	}

	issues := checkUnquotedStructKey(fc)
	if len(issues) == 0 {
		t.Fatal("expected UNQUOTED_STRUCT_KEY to flag struct literal immediately after '?'")
	}
}

func TestRound5_ScanPoundExprsSkipsCommentsAndQuotedTagAngle(t *testing.T) {
	t.Parallel()

	body := `<!--- #evalInComment()# ---><cfset x = "a > b" & "#inTag#">#realCall()#<cfscript>writeOutput("#inScript#");</cfscript>`

	var seen []string

	scanPoundExprs(body, 0, func(code string, _ int) {
		seen = append(seen, code)
	})

	if len(seen) != 1 || seen[0] != "realCall()" {
		t.Fatalf("scanPoundExprs extracted %q, want [\"realCall()\"]", seen)
	}
}

func TestRound5_ScanHashXSSSkipsCFTagsScriptAndQuery(t *testing.T) {
	t.Parallel()

	src := `<cfoutput>
	<cfset safeAssign = "#url.a#">
	<cfscript>var s = "#url.b#";</cfscript>
	<cfquery name="q">SELECT * FROM t WHERE x = '#url.c#'</cfquery>
	<div>#url.d#</div>
</cfoutput>`

	fc := &FileContext{Path: "page.cfm", Content: []byte(src)}
	defer fc.Close()

	issues := checkXSSUnescapedOutput(fc)
	if len(issues) != 1 {
		t.Fatalf("expected exactly 1 XSS issue (only for #url.d# in HTML), got %d: %+v", len(issues), issues)
	}

	if !strings.Contains(issues[0].Message, "url.d") {
		t.Fatalf("expected XSS issue for url.d, got %q", issues[0].Message)
	}
}

func TestRound5_FunctionAccessRemotePrecision(t *testing.T) {
	t.Parallel()

	src := `component {
		function init() {
			remote = function() {};
			var cfg = { remote: function() {} };
			return cfg;
		}
		remote com.app.User[] function getUsers() { return []; }
		function postAttr() access="remote" { return 1; }
		remote function overridden() access="private" { return 2; }
	}`

	fc := &FileContext{Path: "Api.cfc", Content: []byte(src)}
	defer fc.Close()

	issues := checkFunctionAccessRemote(fc)
	if len(issues) != 2 {
		t.Fatalf("expected 2 FUNCTION_ACCESS_REMOTE issues (getUsers, postAttr), got %d: %+v", len(issues), issues)
	}

	hasGetUsers, hasPostAttr := false, false

	for _, iss := range issues {
		if strings.Contains(iss.Message, "getUsers") {
			hasGetUsers = true
		}

		if strings.Contains(iss.Message, "postAttr") {
			hasPostAttr = true
		}
	}

	if !hasGetUsers || !hasPostAttr {
		t.Fatalf("unexpected FUNCTION_ACCESS_REMOTE targets: %+v", issues)
	}
}
