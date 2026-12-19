package parser

import (
	"strings"
	"testing"
)

func wantColumns(t *testing.T, label, src, function, want string) {
	t.Helper()

	cols, ok := ReturnedQueryColumns(src, function)
	if got := strings.Join(cols, ","); !ok || !strings.EqualFold(got, want) {
		t.Errorf("%s: columns %q ok=%v, want %q", label, got, ok, want)
	}
}

func TestReviewReturnedQueryColumnsWithModifiers(t *testing.T) {
	for _, head := range []string{"public query function", "public any function", "private query function", "public static function"} {
		src := "component { " + head + ` getUsers() { return queryExecute("SELECT id FROM u"); } }`
		wantColumns(t, head, src, "getUsers", "id")
	}
}

func TestReviewReturnedQueryColumnsReadOnlyTheNamedFunction(t *testing.T) {
	a := "<cffunction name=\"getA\">\n<cfquery name=\"q\">SELECT id FROM t</cfquery>\n<cfreturn q>\n</cffunction>\n"

	wantColumns(t, "another returns true", "<cfcomponent>\n<cfscript>\nfunction other(){ return true; }\n</cfscript>\n"+a+"</cfcomponent>", "getA", "id")

	none := "<cfcomponent>\n<cfscript>\nfunction other(){ return queryNew(\"x\"); }\n</cfscript>\n<cffunction name=\"getB\">\n</cffunction>\n</cfcomponent>"
	if cols, ok := ReturnedQueryColumns(none, "getB"); ok {
		t.Errorf("getB was given another function's columns %q", cols)
	}
}

func TestReviewReturnInAnArrowBodyIsNotTheFunctions(t *testing.T) {
	src := "component { function f(arr) { var q = queryNew(\"id\"); arr.each((x) => { return; }); return q; } }"
	wantColumns(t, "arrow", src, "f", "id")
}

func TestReviewCfreturnQueryExecuteIsNotReadPastItsCall(t *testing.T) {
	src := "<cfcomponent>\n<cffunction name=\"a\">\n<cfreturn queryExecute(\"SELECT id FROM t\")>\n</cffunction>\n" +
		"<cffunction name=\"x\" returntype=\"void\">\n</cffunction>\n</cfcomponent>"
	wantColumns(t, "cfreturn", src, "a", "id")
}

func TestReviewQueryCallWithNoSemicolon(t *testing.T) {
	for label, src := range map[string]string{
		"script":       "component {\nfunction run() {\n var rows = svc.getUsers()\n var n = 1\n rows.\n}\n}\n",
		"cfset":        "<cfset rows = svc.getUsers()>\n<cfset n = 1>\n<cfoutput>#rows.",
		"cfset closed": "<cfset rows = svc.getUsers() />\n<cfoutput>#rows.",
	} {
		recv, method, ok := QuerySourceCall(src, "rows", strings.LastIndex(src, "rows."), nil)
		if !ok || recv != "svc" || method != "getUsers" {
			t.Errorf("%s: (%q, %q, %v)", label, recv, method, ok)
		}
	}

	for _, suffix := range []string{" > 1", "\n .len()", "\n and x", "\n & 'a'", "\n [1]"} {
		src := "component { function run(){var n = svc.users()" + suffix + "\n n."
		if _, _, ok := QuerySourceCall(src, "n", len(src), nil); ok {
			t.Errorf("accepted the call followed by %q", suffix)
		}
	}
}

func TestReviewQuerySourceCallStaysInItsScope(t *testing.T) {
	src := "<cfset rows = svc.getUsers()>\n<cffunction name=\"f\">\n<cfoutput>#rows."
	from := strings.Index(src, "<cffunction")

	if _, _, ok := QuerySourceCall(src, "rows", len(src), &QueryScope{From: from, To: len(src)}); ok {
		t.Error("an assignment before the scope was taken")
	}
}
