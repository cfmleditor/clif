package parser

import (
	"strings"
	"testing"

	"go.lsp.dev/uri"
)

func TestParseStandaloneNewWithStringAndDynamicPath(t *testing.T) {
	src := `component {
	function run(required class) {
		var reg = {};
		reg["a"] = new "#getLoggerClass(arguments.class)#"(argumentCollection = arguments)
			.setLogBox(this)
			.setColdBox(variables.coldbox);
		var u = new "models.User"().save();
	}
}`

	pr := ParseWithOptions(uri.File("/test/LogBox.cfc"), src, &ParseOptions{ExtractCalls: true, ScanAllScopes: true})

	var sawGetLogger, sawSetLogBox, sawSetColdBox, sawSave bool

	calls := pr.AllCalls()
	for i := range calls {
		c := &calls[i]
		switch strings.ToLower(c.FuncName) {
		case "getloggerclass":
			sawGetLogger = true
		case "setlogbox":
			sawSetLogBox = true

			if c.Component != "$any" {
				t.Errorf("setLogBox Component = %q, want $any", c.Component)
			}
		case "setcoldbox":
			sawSetColdBox = true

			if c.Component != "$any" {
				t.Errorf("setColdBox Component = %q, want $any", c.Component)
			}
		case "save":
			sawSave = true

			if c.Component != "models.User" {
				t.Errorf("save Component = %q, want models.User", c.Component)
			}
		}
	}

	if !sawGetLogger || !sawSetLogBox || !sawSetColdBox || !sawSave {
		t.Fatalf("missing expected calls (got %+v): getLogger=%v setLogBox=%v setColdBox=%v save=%v", calls, sawGetLogger, sawSetLogBox, sawSetColdBox, sawSave)
	}
}

func TestDynamicBracketInvocationIsNotRecordedAsLiteralCall(t *testing.T) {
	src := `component {
	function run(required type) {
		this["on#arguments.type#Exception"](getArg());
		variables[arguments.type]().after();
	}
}`

	pr := ParseWithOptions(uri.File("/test/Handler.cfc"), src, &ParseOptions{ExtractCalls: true, ScanAllScopes: true})

	var sawGetArg, sawAfter bool

	for _, c := range pr.AllCalls() {
		switch strings.ToLower(c.FuncName) {
		case "this[]", "variables[]":
			t.Errorf("dynamic bracket call recorded as literal call: %+v", c)
		case "getarg":
			sawGetArg = true
		case "after":
			sawAfter = true

			if c.Component != "$any" {
				t.Errorf("chained call after dynamic bracket invocation has Component=%q, want $any", c.Component)
			}
		}
	}

	if !sawGetArg || !sawAfter {
		t.Fatalf("expected nested/chained calls to survive: getArg=%v after=%v", sawGetArg, sawAfter)
	}
}
