package parser

import (
	"errors"
	"strings"
	"testing"
)

func TestRound4_EnclosingRegionAndMidFileInjectedNames(t *testing.T) {
	t.Parallel()

	pad := strings.Repeat("// padding line for mid-file offset\n", 200)
	src := "component {\n" + pad + "\tfunction run() {\n\t\tvar s = getInstance(\"UserService\");\n\t}\n}\n"

	at := strings.Index(src, "UserService") + 2

	reg, ok := EnclosingRegion(src, at)
	if !ok {
		t.Fatal("EnclosingRegion returned false")
	}

	if reg.Kind != RegionScript {
		t.Fatalf("got region kind %v, want RegionScript", reg.Kind)
	}

	winStart := max(reg.Offset, at-256)
	winEnd := min(reg.Offset+len(reg.Text), at+256)
	names := InjectedNamesInRegion(src[winStart:winEnd], winStart, reg.Kind)

	found := false

	for _, n := range names {
		if n.Name == "UserService" && n.Start == strings.Index(src, "UserService") {
			found = true
		}
	}

	if !found {
		t.Fatalf("expected UserService injected name in mid-file script window, got %+v", names)
	}
}

func TestRound4_MultilinePropertyInject(t *testing.T) {
	t.Parallel()

	scriptSrc := "component {\n\tproperty\n\t\tname=\"userService\"\n\t\tdefault=\"\"\n\t\tinject;\n\tfunction run() {\n\t\tvar x = inject;\n\t}\n}\n"
	names := InjectedNames(scriptSrc)

	implied := false

	for _, n := range names {
		if n.Name == "userService" && n.Implied {
			implied = true
		}
	}

	if !implied {
		t.Fatalf("expected implied inject for multiline script property, got %+v", names)
	}

	// Ensure `var x = inject;` inside run() did not produce a second implied inject.
	impliedCount := 0

	for _, n := range names {
		if n.Implied {
			impliedCount++
		}
	}

	if impliedCount != 1 {
		t.Fatalf("got %d implied injects, want 1: %+v", impliedCount, names)
	}

	tagSrc := "<cfcomponent>\n\t<cfproperty\n\t\tname=\"orderService\"\n\t\tinject>\n</cfcomponent>\n"
	tagNames := InjectedNames(tagSrc)

	tagImplied := false

	for _, n := range tagNames {
		if n.Name == "orderService" && n.Implied {
			tagImplied = true
		}
	}

	if !tagImplied {
		t.Fatalf("expected implied inject for multiline cfproperty, got %+v", tagNames)
	}
}

func TestRound4_ArgumentCalledNonCallableAndFlag(t *testing.T) {
	t.Parallel()

	src := "component {\n\tfunction clamp(numeric min, numeric val) {\n\t\treturn min(val, min);\n\t}\n}\n"
	spans := FunctionSpansOf("a.cfc", src)
	fn := &spans[0]

	if _, err := PlanArgumentRename(src, spans, fn, "min"); !errors.Is(err, ErrNotRenameable) {
		t.Fatalf("expected refusal when numeric arg min is called as function, got err=%v", err)
	}

	// Untyped callable argument sets Called=true so server can check BIFs/inherited methods.
	src2 := "component {\n\tfunction run(cb) {\n\t\treturn cb(1);\n\t}\n}\n"
	spans2 := FunctionSpansOf("a.cfc", src2)

	plan, err := PlanArgumentRename(src2, spans2, &spans2[0], "cb")
	if err != nil {
		t.Fatalf("unexpected error for callable arg cb: %v", err)
	}

	if !plan.Called {
		t.Fatal("expected plan.Called=true for bare call cb(1)")
	}
}

func TestRound4_QoQLocalAndCommentsAndTags(t *testing.T) {
	t.Parallel()

	// Script QoQ with FROM local.rows must refuse local rename.
	scriptSrc := "component {\n\tfunction f() {\n\t\tvar rows = queryNew('id');\n\t\treturn queryExecute(\"SELECT * FROM local.rows\", {}, {dbtype: \"query\"});\n\t}\n}\n"
	spans := FunctionSpansOf("a.cfc", scriptSrc)
	at := strings.Index(scriptSrc, "rows")

	if _, err := PlanLocalRename(scriptSrc, spans, at); !errors.Is(err, ErrNotRenameable) {
		t.Fatalf("expected refusal for script QoQ FROM local.rows, got %v", err)
	}

	// Tag QoQ with FROM local.rows must refuse local rename.
	tagSrc := "<cfcomponent>\n<cffunction name=\"f\">\n\t<cfset var rows = queryNew('id')>\n\t<cfquery name=\"q\" dbtype=\"query\">SELECT * FROM local.rows</cfquery>\n</cffunction>\n</cfcomponent>\n"
	tagSpans := FunctionSpansOf("a.cfc", tagSrc)
	tagAt := strings.Index(tagSrc, "rows")

	if _, err := PlanLocalRename(tagSrc, tagSpans, tagAt); !errors.Is(err, ErrNotRenameable) {
		t.Fatalf("expected refusal for cfquery QoQ FROM local.rows, got %v", err)
	}

	// Comments and CF tags inside cfquery SQL should not be treated as FROM table references.
	commentSQL := "\"<!--- FROM rows ---> /* FROM rows */ -- FROM rows\nSELECT * FROM other <cfif rows GT 0>WHERE id = 1</cfif>\""
	if ranges, alias := tablesNamed(commentSQL, "rows"); len(ranges) != 0 || alias {
		t.Fatalf("expected comments/tags in SQL to be ignored, got ranges=%v alias=%v", ranges, alias)
	}
}

func TestRound4_UnbracedArrowScope(t *testing.T) {
	t.Parallel()

	// Unbraced arrow using arguments.x must refuse outer argument rename.
	src := "component {\n\tfunction f(x) {\n\t\tvar a = items.map(item => arguments.x);\n\t\treturn x;\n\t}\n}\n"
	spans := FunctionSpansOf("a.cfc", src)

	if _, err := PlanArgumentRename(src, spans, &spans[0], "x"); !errors.Is(err, ErrNotRenameable) {
		t.Fatalf("expected refusal for arguments.x inside unbraced arrow, got %v", err)
	}

	// Unbraced arrow using local.x must refuse outer local rename.
	src2 := "component {\n\tfunction f() {\n\t\tvar x = 1;\n\t\tvar a = items.map(item => local.x);\n\t\treturn x;\n\t}\n}\n"
	spans2 := FunctionSpansOf("a.cfc", src2)
	at := strings.Index(src2, "var x") + 4

	if _, err := PlanLocalRename(src2, spans2, at); !errors.Is(err, ErrNotRenameable) {
		t.Fatalf("expected refusal for local.x inside unbraced arrow, got %v", err)
	}
}

func TestRound4_DocCommentParamNamedParam(t *testing.T) {
	t.Parallel()

	src := "component {\n\t/**\n\t * @param param The param value\n\t * @param other Other value\n\t * @param.hint Extra hint\n\t */\n\tfunction f(param, other) {\n\t\treturn param;\n\t}\n}\n"
	spans := FunctionSpansOf("a.cfc", src)

	plan, err := PlanArgumentRename(src, spans, &spans[0], "param")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	firstTag := strings.Index(src, "@param param") + 1
	secondTag := strings.Index(src, "@param other") + 1
	argInFirst := strings.Index(src, "@param param") + len("@param ")
	hintTag := strings.Index(src, "@param.hint") + 1

	for _, r := range plan.Ranges {
		if r[0] == firstTag {
			t.Fatalf("must not rename @param tag keyword at %d", firstTag)
		}

		if r[0] == secondTag {
			t.Fatalf("must not rename @param tag keyword for other arg at %d", secondTag)
		}
	}

	hasArgInFirst, hasHint := false, false

	for _, r := range plan.Ranges {
		if r[0] == argInFirst {
			hasArgInFirst = true
		}

		if r[0] == hintTag {
			hasHint = true
		}
	}

	if !hasArgInFirst || !hasHint {
		t.Fatalf("expected doc ranges for param arg (%v) and @param.hint (%v), got %v", hasArgInFirst, hasHint, plan.Ranges)
	}
}

func TestRound4_NamedFunctionAtInterfaceMethod(t *testing.T) {
	t.Parallel()

	src := "interface {\n\tpublic void function save(required numeric id);\n}\n"
	spans := FunctionSpansOf("IUser.cfc", src)
	at := strings.Index(src, "id")

	fn := NamedFunctionAt(spans, at)
	if fn == nil {
		t.Fatal("NamedFunctionAt returned nil for interface method")
	}

	if fn.Name != "save" {
		t.Fatalf("got %q, want save", fn.Name)
	}

	plan, err := PlanArgumentRename(src, spans, fn, "id")
	if err != nil {
		t.Fatalf("PlanArgumentRename on interface method failed: %v", err)
	}

	if len(plan.Ranges) != 1 || src[plan.Ranges[0][0]:plan.Ranges[0][1]] != "id" {
		t.Fatalf("unexpected ranges: %v", plan.Ranges)
	}
}

func TestRound4_NonArgumentCursorReturnsNoVariable(t *testing.T) {
	t.Parallel()

	src := "component {\n\tfunction f(x) {\n\t\t// x in comment\n\t\tvar s = { x: 1 };\n\t\treturn user.x();\n\t}\n}\n"
	spans := FunctionSpansOf("a.cfc", src)

	for _, needle := range []string{"// x", "{ x:", "user.x"} {
		at := strings.Index(src, needle) + len(needle) - 1
		if needle == "{ x:" {
			at = strings.Index(src, needle) + 2
		}

		if _, err := PlanLocalRename(src, spans, at); !errors.Is(err, ErrNoVariable) {
			t.Fatalf("cursor on %q: expected ErrNoVariable, got %v", needle, err)
		}

		if IsArgumentCursor(src, spans, &spans[0], at, "x") {
			t.Fatalf("cursor on %q: IsArgumentCursor should be false", needle)
		}
	}

	tagSrc := "<cfcomponent>\n<cffunction name=\"f\">\n\t<cfargument name=\"x\">\n\t<cfset user.x()>\n</cffunction>\n</cfcomponent>\n"
	tagSpans := FunctionSpansOf("a.cfc", tagSrc)
	tagAt := strings.Index(tagSrc, "user.x") + len("user.")

	if _, err := PlanLocalRename(tagSrc, tagSpans, tagAt); !errors.Is(err, ErrNoVariable) {
		t.Fatalf("tag cursor on user.x: expected ErrNoVariable, got %v", err)
	}
}

func TestRound4_TagCatchShadowingOuterFunction(t *testing.T) {
	t.Parallel()

	src := `<cfcomponent>
<cffunction name="f">
	<cfargument name="err">
	<cfscript>
		try {
			doWork();
		} catch (any err) {
			return err;
		}
	</cfscript>
</cffunction>
</cfcomponent>
`
	spans := FunctionSpansOf("a.cfc", src)
	at := strings.Index(src, "return err") + len("return ")

	if _, err := PlanLocalRename(src, spans, at); !errors.Is(err, ErrNotRenameable) {
		t.Fatalf("expected refusal when cfscript catch shadows outer cfargument, got %v", err)
	}

	src2 := `<cfcomponent>
<cffunction name="f">
	<cfset var err = "">
	<cfscript>
		try {
			doWork();
		} catch (any err) {
			return err;
		}
	</cfscript>
</cffunction>
</cfcomponent>
`
	spans2 := FunctionSpansOf("a.cfc", src2)
	at2 := strings.Index(src2, "return err") + len("return ")

	if _, err := PlanLocalRename(src2, spans2, at2); !errors.Is(err, ErrNotRenameable) {
		t.Fatalf("expected refusal when cfscript catch shadows outer cfset var, got %v", err)
	}
}

func TestRound4_LocalScopeKeywordFalseRefusals(t *testing.T) {
	t.Parallel()

	// Whole `local` scope does not expose arguments.
	srcArg := "component {\n\tfunction f(x) {\n\t\tvar y = x;\n\t\treturn local;\n\t}\n}\n"
	spansArg := FunctionSpansOf("a.cfc", srcArg)

	if _, err := PlanArgumentRename(srcArg, spansArg, &spansArg[0], "x"); err != nil {
		t.Fatalf("unexpected refusal for argument rename when function uses local scope: %v", err)
	}

	// Whole `local` inside nested closure does not touch outer local.
	srcClosure := "component {\n\tfunction f() {\n\t\tvar x = 1;\n\t\tvar g = function() { return local; };\n\t\treturn x;\n\t}\n}\n"
	spansClosure := FunctionSpansOf("a.cfc", srcClosure)
	atClosure := strings.Index(srcClosure, "var x") + 4

	if _, err := PlanLocalRename(srcClosure, spansClosure, atClosure); err != nil {
		t.Fatalf("unexpected refusal when nested closure uses local: %v", err)
	}

	// `local` as struct key / named arg label is not the local scope.
	srcLabel := "component {\n\tfunction f() {\n\t\tvar x = { local: 1 };\n\t\treturn x;\n\t}\n}\n"
	spansLabel := FunctionSpansOf("a.cfc", srcLabel)
	atLabel := strings.Index(srcLabel, "var x") + 4

	if _, err := PlanLocalRename(srcLabel, spansLabel, atLabel); err != nil {
		t.Fatalf("unexpected refusal when local is a struct key: %v", err)
	}
}

func TestRound4_ArgumentStringQoQAndCfcatchTakenAndArrowFnAndClosureTags(t *testing.T) {
	t.Parallel()

	// #37: evaluate("arguments.x") and prose strings containing "arguments.x" when function also runs an unrelated QoQ should NOT refuse,
	// whereas an actual QoQ SELECT * FROM arguments.x MUST refuse.
	src37 := "component {\n\tfunction f(x) {\n\t\tvar a = evaluate(\"arguments.x\");\n\t\tvar msg = \"error reading arguments.x value\";\n\t\tvar q = queryExecute(\"SELECT * FROM other\", {}, {dbtype: \"query\"});\n\t\treturn x;\n\t}\n}\n"
	spans37 := FunctionSpansOf("a.cfc", src37)

	if _, err := PlanArgumentRename(src37, spans37, &spans37[0], "x"); err != nil {
		t.Fatalf("unexpected refusal for unrelated/evaluated string arguments.x: %v", err)
	}

	src37QoQ := "component {\n\tfunction f(x) {\n\t\treturn queryExecute(\"SELECT * FROM arguments.x\", {}, {dbtype: \"query\"});\n\t}\n}\n"
	spans37QoQ := FunctionSpansOf("a.cfc", src37QoQ)

	if _, err := PlanArgumentRename(src37QoQ, spans37QoQ, &spans37QoQ[0], "x"); !errors.Is(err, ErrNotRenameable) {
		t.Fatalf("expected refusal for QoQ FROM arguments.x, got %v", err)
	}

	// #38: <cfcatch name="err"> records takenCatch.
	src38 := "<cfcomponent>\n<cffunction name=\"f\">\n\t<cfset var count = 1>\n\t<cftry><cfcatch name=\"err\"></cfcatch></cftry>\n\t<cfreturn count>\n</cffunction>\n</cfcomponent>\n"
	spans38 := FunctionSpansOf("a.cfc", src38)
	at38 := strings.Index(src38, "var count") + 4

	plan38, err := PlanLocalRename(src38, spans38, at38)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if got := plan38.Taken["err"]; got != takenCatch {
		t.Fatalf("got Taken[err]=%q, want %q", got, takenCatch)
	}

	// #39: arrow function assigned to local variable is renameable; Comp::x() does not mark x called.
	src39 := "component {\n\tfunction f() {\n\t\tvar fn = x => x * 2;\n\t\treturn fn(3);\n\t}\n}\n"
	spans39 := FunctionSpansOf("a.cfc", src39)
	at39 := strings.Index(src39, "var fn") + 4

	if _, err := PlanLocalRename(src39, spans39, at39); err != nil {
		t.Fatalf("unexpected refusal for arrow-assigned local fn: %v", err)
	}

	src39b := "component {\n\tfunction f() {\n\t\tvar x = 1;\n\t\tvar y = Comp::x();\n\t\treturn x;\n\t}\n}\n"
	spans39b := FunctionSpansOf("a.cfc", src39b)
	at39b := strings.Index(src39b, "var x") + 4

	if _, err := PlanLocalRename(src39b, spans39b, at39b); err != nil {
		t.Fatalf("unexpected refusal when Comp::x() appears alongside local x: %v", err)
	}

	// #40: planClosureArgument refuses CF tags inside iterator closure.
	src40 := "component {\n\tfunction f() {\n\t\titems.each(function(item) { ```<cfset x = item>``` });\n\t}\n}\n"
	spans40 := FunctionSpansOf("a.cfc", src40)
	at40 := strings.Index(src40, "function(item)") + len("function(")

	if _, err := PlanLocalRename(src40, spans40, at40); !errors.Is(err, ErrNotRenameable) {
		t.Fatalf("expected refusal for closure argument with CF tag island, got %v", err)
	}
}
