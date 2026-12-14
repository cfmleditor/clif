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
		variables.listener[arguments.type](el);
		mails = variables.listener[arguments.type](getFetchArg());
		var q = ss["new"]("a,b,c");
		myArray = arrayNew["numeric"](1);
	}
}`

	pr := ParseWithOptions(uri.File("/test/Handler.cfc"), src, &ParseOptions{ExtractCalls: true, ScanAllScopes: true})

	var sawGetArg, sawGetFetchArg, sawAfter bool

	for _, c := range pr.AllCalls() {
		if strings.HasSuffix(c.FuncName, "[]") {
			t.Errorf("dynamic bracket call recorded as literal call: %+v", c)
		}

		switch strings.ToLower(c.FuncName) {
		case "getarg":
			sawGetArg = true
		case "getfetcharg":
			sawGetFetchArg = true
		case "after":
			sawAfter = true

			if c.Component != "$any" {
				t.Errorf("chained call after dynamic bracket invocation has Component=%q, want $any", c.Component)
			}
		}
	}

	if !sawGetArg || !sawGetFetchArg || !sawAfter {
		t.Fatalf("expected nested/chained calls to survive: getArg=%v getFetchArg=%v after=%v", sawGetArg, sawGetFetchArg, sawAfter)
	}
}

func TestApplyExpressionMappingsNormalizesReturnComponent(t *testing.T) {
	src := `component {
	private any function getBundle(required bundlePath) {
		var bundle = createObject("component", "#arguments.bundlePath#");
		return bundle;
	}

	function run(required bundlePath) {
		var target = getBundle(arguments.bundlePath);
		target.getDebugBuffer();
	}
}`

	pr := ParseWithOptions(uri.File("/test/TestBox.cfc"), src, &ParseOptions{ExtractCalls: true, ScanAllScopes: true})

	var gotReturn string

	for _, fn := range pr.Funcs {
		if strings.EqualFold(fn.Name, "getBundle") {
			gotReturn = fn.ReturnComponent
		}
	}

	if gotReturn != "$any" {
		t.Fatalf("getBundle ReturnComponent = %q, want $any", gotReturn)
	}

	var sawTargetRef bool

	for _, refs := range pr.funcRefsMap {
		for _, ref := range refs {
			if strings.EqualFold(ref.Variable, "target") {
				sawTargetRef = true

				if ref.Component != "$any" {
					t.Errorf("target ComponentRef = %q, want $any", ref.Component)
				}
			}
		}
	}

	if !sawTargetRef {
		t.Fatal("expected ComponentRef for target")
	}
}
