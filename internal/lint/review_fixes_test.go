package lint

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
)

// runNativeRuleIssues is runNativeRule with the whole issues, for a test that
// looks at a message, a variable or a line.
func runNativeRuleIssues(t *testing.T, filename, code, src string) []report.RunIssue {
	t.Helper()

	dir := t.TempDir()
	rc := `{"inheritParent": false, "includes": [{"code": "` + code + `"}]}`

	if err := os.WriteFile(filepath.Join(dir, ".cflintrc"), []byte(rc), 0o600); err != nil {
		t.Fatal(err)
	}

	file := filepath.Join(dir, filename)
	if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	run, err := NewNativeRunner(DefaultRegistry, "", "test").Lint(context.Background(), []string{file})
	if err != nil {
		t.Fatalf("Lint(%s): %v", code, err)
	}

	return run.Issues
}

// TestAGlobalLiteralIsCountedOutsideFunctionsOnly: CFLint counts a literal
// inside a function as local (per function) and one outside every function as
// global. The global rule counted the whole file, function bodies included, so
// a literal repeated in a function was reported twice, once by each rule
// (TestBox: 814 global findings against CFLint's 48).
func TestAGlobalLiteralIsCountedOutsideFunctionsOnly(t *testing.T) {
	src := "component {\n" +
		"\tfunction a() { x = \"md5\"; y = \"md5\"; z = \"md5\"; w = \"md5\"; }\n" +
		"\tfunction b() { x = \"md5\"; }\n" +
		"}\n"

	if got := runNativeRuleIssues(t, "svc.cfc", "GLOBAL_LITERAL_VALUE_USED_TOO_OFTEN", src); len(got) != 0 {
		t.Errorf("literals inside functions were counted as global: %d findings", len(got))
	}

	outside := "<cfset a = \"md5\">\n<cfset b = \"md5\">\n<cfset c = \"md5\">\n<cfset d = \"md5\">\n"
	if got := runNativeRuleIssues(t, "page.cfm", "GLOBAL_LITERAL_VALUE_USED_TOO_OFTEN", outside); len(got) != 1 {
		t.Errorf("a literal repeated four times outside functions: %d global findings, want 1", len(got))
	}
}

// TestALocalLiteralSaysTheSameFile: the local rule printed the global rule's
// message ("one or more files"); CFLint's local message names the same file.
func TestALocalLiteralSaysTheSameFile(t *testing.T) {
	src := "component {\n\tfunction a() { x = \"md5\"; y = \"md5\"; z = \"md5\"; w = \"md5\"; }\n}\n"

	got := runNativeRuleIssues(t, "svc.cfc", "LOCAL_LITERAL_VALUE_USED_TOO_OFTEN", src)
	if len(got) != 1 {
		t.Fatalf("got %d local findings, want 1", len(got))
	}

	if msg := got[0].Message; !strings.Contains(msg, "in the same file") || strings.Contains(msg, "one or more files") {
		t.Errorf("local literal message = %q, want CFLint's \"in the same file\"", msg)
	}
}

// TestAScriptTagStatementIsNoMissingSemicolon: a script-syntax tag statement
// (`thread`, `application`, `lock`, ...) may open on a line of its own with its
// attributes on the next; that is not a statement missing its semicolon.
func TestAScriptTagStatementIsNoMissingSemicolon(t *testing.T) {
	for _, tag := range []string{"thread", "application", "lock", "transaction", "savecontent"} {
		src := "component {\n\tfunction run() {\n\t\t" + tag + "\n\t\t\tname = \"x\" {\n\t\t}\n\t}\n}\n"
		if got := runNativeRuleIssues(t, "svc.cfc", "MISSING_SEMI", src); len(got) != 0 {
			t.Errorf("%s opening a script tag statement: %d MISSING_SEMI findings, want none", tag, len(got))
		}
	}

	// The rule itself still fires on what it is meant for.
	if got := runNativeRuleIssues(t, "svc.cfc", "MISSING_SEMI", "component {\n\tfunction run() {\n\t\tname_1\n\t\tother = 1;\n\t}\n}\n"); len(got) != 1 {
		t.Errorf("a bare identifier statement: %d MISSING_SEMI findings, want 1", len(got))
	}
}

// TestADollarNameIsCheckedWhereItIsRead: CFLint checks a variable read with an
// invalid character in its name (TestBox's `$assert.isEqual( ... )`), and the
// native rule checked only reads starting with an uppercase letter.
func TestADollarNameIsCheckedWhereItIsRead(t *testing.T) {
	src := "component {\n\tfunction run() {\n\t\t$assert.isEqual( 1, 1 );\n\t}\n}\n"

	got := runNativeRuleIssues(t, "svc.cfc", "VAR_INVALID_NAME", src)
	if len(got) != 1 || got[0].Locations[0].Variable != "$assert" {
		t.Errorf("a read of $assert: %+v, want one VAR_INVALID_NAME for $assert", got)
	}
}

// TestCompareRunsPairsAFindingAtAnotherLine: CFLint and the native engine can
// place one finding on different lines (an argument's line, or its function's),
// and matching by line alone counted that as two disagreements, a third of the
// differences --compare reported on TestBox. A finding left unmatched on each
// side with the same file, rule and variable is the same finding.
func TestCompareRunsPairsAFindingAtAnotherLine(t *testing.T) {
	withVar := func(file string, line int, rule, variable string) report.RunIssue {
		ri := makeRunIssue(file, line, 1, rule, "INFO", "")
		ri.Locations[0].Variable = variable

		return ri
	}

	native := &report.Run{Issues: []report.RunIssue{
		withVar("a.cfc", 55, "ARG_HINT_MISSING_SCRIPT", "buildID"),
		withVar("a.cfc", 70, "ARG_HINT_MISSING_SCRIPT", "same"),
		withVar("a.cfc", 90, "ARG_HINT_MISSING_SCRIPT", "other"),
	}}
	cflintRun := &report.Run{Issues: []report.RunIssue{
		withVar("a.cfc", 53, "ARG_HINT_MISSING_SCRIPT", "buildid"),
		withVar("a.cfc", 70, "ARG_HINT_MISSING_SCRIPT", "same"),
		withVar("a.cfc", 91, "ARG_HINT_MISSING_SCRIPT", "different"),
	}}

	cmp := CompareRuns(native, cflintRun)

	if cmp.Matched != 1 {
		t.Errorf("Matched = %d, want 1 (line 70)", cmp.Matched)
	}

	if cmp.MatchedOtherLine != 1 {
		t.Errorf("MatchedOtherLine = %d, want 1 (buildID at 55 and 53)", cmp.MatchedOtherLine)
	}

	if len(cmp.OnlyNative) != 1 || len(cmp.OnlyCFLint) != 1 {
		t.Errorf("only-native %d, only-cflint %d, want 1 each (other at 90, different at 91)", len(cmp.OnlyNative), len(cmp.OnlyCFLint))
	}

	if out := FormatComparison(&cmp, 0, 0, 0); !strings.Contains(out, "1 matched at another line") {
		t.Errorf("the summary does not count the finding matched at another line:\n%s", out)
	}
}

// TestPrefixAndPostfixRulesFlagWhatCFLintFlags pins the names the four
// *_HAS_PREFIX_OR_POSTFIX rules flag to what CFLint flags for them, as CFLint
// itself answered for a file declaring each candidate: the prefixes s, st,
// str, o, obj, b, q, a, arr, this and my, and the postfixes S, Q, O, Str, Obj
// and Arr. The native lists held a dozen more (i, n, d, fn, Date, List,
// String, ...) and lacked this, my and the one-letter postfixes, so on
// ContentBox it flagged expirationDate and missed oCurrentAuthor's sibling
// thisSubMenu.
func TestPrefixAndPostfixRulesFlagWhatCFLintFlags(t *testing.T) {
	flagged := []string{"sName", "stData", "strName", "oUser", "objUser", "bFlag", "qData", "aList", "arrList", "thisThing", "myThing", "nameStr", "userObj", "itemArr", "dataQ", "dataS", "userO"}
	clean := []string{"iCount", "nCount", "dDate", "dtDate", "fnCall", "vValue", "lList", "gGlobal", "intCount", "numCount", "boolFlag", "qryData", "userObject", "listArray", "dataQry", "flagBool", "countInt", "countNum", "itemList", "expirationDate", "nameString", "dataStruct", "dataQuery", "plainname", "thisTag"}

	for _, name := range flagged {
		if !hasPrefixOrPostfix(name) {
			t.Errorf("%s is not taken for a prefixed or postfixed name; CFLint flags it", name)
		}
	}

	for _, name := range clean {
		if hasPrefixOrPostfix(name) {
			t.Errorf("%s is taken for a prefixed or postfixed name; CFLint does not flag it", name)
		}
	}
}

// TestPrefixAndPostfixMessagesAreCFLints: each rule words its message as
// CFLint does.
func TestPrefixAndPostfixMessagesAreCFLints(t *testing.T) {
	for _, c := range []struct{ code, file, src, want string }{
		{"VAR_HAS_PREFIX_OR_POSTFIX", "svc.cfc", "component {\n\tfunction run() {\n\t\tvar sName = 1;\n\t\treturn sName;\n\t}\n}\n", "Variable has prefix or postfix sName and could be named better."},
		{"ARGUMENT_HAS_PREFIX_OR_POSTFIX", "svc.cfc", "component {\n\tfunction run( userObj ) { return arguments.userObj; }\n}\n", "Argument has prefix or postfix userObj and could be named better."},
		{"METHOD_HAS_PREFIX_OR_POSTFIX", "svc.cfc", "component {\n\tfunction userObj() { return 1; }\n}\n", "Method name userObj has prefix or postfix and could be named better."},
		{"COMPONENT_HAS_PREFIX_OR_POSTFIX", "sComp.cfc", "component {\n}\n", "Component name sComp has prefix or postfix and could be named better."},
	} {
		got := runNativeRuleIssues(t, c.file, c.code, c.src)
		if len(got) != 1 {
			t.Errorf("%s: %d findings, want 1", c.code, len(got))

			continue
		}

		if msg := got[0].Locations[0].Message; msg != c.want {
			t.Errorf("%s: message %q, want %q", c.code, msg, c.want)
		}
	}
}

// TestAnInterfaceMethodsReturnTypeIsRead: an interface method has no body, and
// the return type was read from its header only up to the body, so every
// typed interface method was reported as missing one (ContentBox's
// `Author function authenticate( ... );`).
func TestAnInterfaceMethodsReturnTypeIsRead(t *testing.T) {
	for name, src := range map[string]string{
		"one line":   "interface {\n\tAuthor function authenticate( required username );\n}\n",
		"multi-line": "interface {\n\tAuthor function authenticate(\n\t\trequired username,\n\t\tboolean logThemIn = false\n\t);\n}\n",
	} {
		if got := runNativeRule(t, "I.cfc", "FUNCTION_TYPE_MISSING", src); len(got) != 0 {
			t.Errorf("%s: a typed interface method is reported as missing a return type", name)
		}
	}

	if got := runNativeRule(t, "I.cfc", "FUNCTION_TYPE_MISSING", "interface {\n\tfunction authenticate( required username );\n}\n"); len(got) != 1 {
		t.Errorf("an untyped interface method: %d findings, want 1", len(got))
	}

	if got := runNativeRule(t, "I.cfc", "FUNCTION_TYPE_ANY", "interface {\n\tany function authenticate( required username );\n}\n"); len(got) != 1 {
		t.Errorf("an interface method typed any: %d FUNCTION_TYPE_ANY findings, want 1", len(got))
	}
}

// TestAnUntypedArgumentNamesItsFunction: CFLint names the function an
// ARG_TYPE_MISSING finding is in, as the native engine's other argument rules
// do; this one left it empty, in the JSON and SARIF reports.
func TestAnUntypedArgumentNamesItsFunction(t *testing.T) {
	for name, src := range map[string]string{
		"script": "component {\n\tfunction run( event ) { return arguments.event; }\n}\n",
		"tag":    "<cfcomponent>\n<cffunction name=\"run\">\n<cfargument name=\"event\">\n<cfreturn arguments.event>\n</cffunction>\n</cfcomponent>\n",
	} {
		got := runNativeRuleIssues(t, "svc.cfc", "ARG_TYPE_MISSING", src)
		if len(got) != 1 {
			t.Errorf("%s: %d findings, want 1", name, len(got))

			continue
		}

		if fn := got[0].Locations[0].Function; fn != "run" {
			t.Errorf("%s: the finding names function %q, want run", name, fn)
		}
	}
}

// TestCodeAfterANestedFunctionIsInsideTheOuterOne: whether an offset is in a
// function body walked back from the last function starting before it and
// stopped at the first that had ended, so code after a named function nested
// in another's body was taken for code outside every function. The literal,
// naming and global-scope rules all ask this.
func TestCodeAfterANestedFunctionIsInsideTheOuterOne(t *testing.T) {
	src := "component {\n\tfunction outer() {\n\t\tfunction inner() { return 1; }\n\t\tvar after = \"x\";\n\t\treturn after;\n\t}\n\tvar top = \"y\";\n}\n"

	idx := newSpanIndex(parser.Parse(cfpath.ToURI("/w/S.cfc"), src).FunctionSpans())

	if !idx.inBody(strings.Index(src, `"x"`)) {
		t.Error("code after a nested function is taken for code outside every function")
	}

	if idx.inBody(strings.Index(src, `"y"`)) {
		t.Error("code after every function is taken for code inside one")
	}

	if !idx.inBody(strings.Index(src, "return 1")) {
		t.Error("the nested function's own body is not inside a function")
	}
}
