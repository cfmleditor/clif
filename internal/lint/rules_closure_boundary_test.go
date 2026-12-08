package lint

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/config"
)

// closureFiller is a comment long enough to put whatever follows it past
// Adobe ColdFusion's first 4096-character parser buffer.
var closureFiller = "<!--- " + strings.Repeat("x", 4200) + " --->\n"

// TestClosureInTagCode: an anonymous closure in tag-based code past the
// first 4096 characters is reported, in a tag's expression and in a
// <cfscript> block, in a .cfc and a .cfm; the forms Adobe ColdFusion's parser
// is not tripped by are not.
func TestClosureInTagCode(t *testing.T) {
	tagCFC := "<cfcomponent output=\"false\">\n" +
		"<cffunction name=\"f\" access=\"public\" returntype=\"any\" output=\"false\">\n" +
		"\t<cfset var keys = [3, 1, 2] />\n" +
		closureFiller + // line 4
		"\t<cfset ArraySort(keys, function(a, b) { return a - b; }) />\n" + // line 5, column 25
		"\t<cfset keys.sort(FUNCTION (a, b) { return a - b; }) />\n" + // line 6, column 19: member call, any case
		"\t<cfset ArraySort(keys, (a, b) => a - b) />\n" + // arrow: not affected
		"\t<cfset ArraySort(keys, VARIABLES.cmp) />\n" + // named function: the fix
		"\t<cfset s = \"function(a) {}\" />\n" + // a string
		"\t<!--- <cfset ArraySort(keys, function(a, b) { return 0; }) /> --->\n" + // a comment
		"\t<cfscript>\n" +
		"\t\tArraySort(keys, function(a, b) { return a - b; });\n" + // line 12, column 19
		"\t\tfunction named(a, b) { return a - b; }\n" + // a declaration, not a closure
		"\t\t// keys.each(function(k) {});\n" + // a comment
		"\t\tx = a.function(1);\n" + // a member named function
		"\t</cfscript>\n" +
		"\t<cfreturn keys />\n" +
		"</cffunction>\n" +
		"</cfcomponent>\n"

	assertClosureIssues(t, "Tag.cfc", tagCFC, "5:25", "6:19", "12:19")

	page := "<cfset keys = [3, 1, 2] />\n" + closureFiller +
		"<cfset ArraySort(keys, function(a, b) { return a - b; }) />\n" + // line 3, column 24
		"<script>\n\tkeys.sort(function(a, b) { return a - b; });\n</script>\n" // JavaScript
	assertClosureIssues(t, "page.cfm", page, "3:24")

	script := "component {\n" + "\t/* " + strings.Repeat("x", 4200) + " */\n" +
		"\tfunction f() {\n\t\tvar keys = [3, 1, 2];\n" +
		"\t\tArraySort(keys, function(a, b) { return a - b; });\n" +
		"\t\treturn keys;\n\t}\n}\n"
	assertClosureIssues(t, "Script.cfc", script) // a script component is not affected

	early := "<cfcomponent>\n<cffunction name=\"f\">\n" +
		"\t<cfset ArraySort(keys, function(a, b) { return a - b; }) />\n" + // inside the first buffer
		"\t<cfscript>keys.each(function(k) {});</cfscript>\n" +
		closureFiller + "</cffunction>\n</cfcomponent>\n"
	assertClosureIssues(t, "Early.cfc", early)

	short := "<cfcomponent>\n<cffunction name=\"f\">\n" +
		"\t<cfset ArraySort(keys, function(a, b) { return a - b; }) />\n</cffunction>\n</cfcomponent>\n"
	assertClosureIssues(t, "Short.cfc", short)
}

// TestClosureInTagCodeCountsJavaCharacters: the 4096 boundary is in Java
// characters, not bytes. A closure whose tag ends past byte 4096 but before
// character 4096, because the text above it is multi-byte, is not reported.
func TestClosureInTagCodeCountsJavaCharacters(t *testing.T) {
	stmt := "<cfset ArraySort(keys, function(a, b) { return a - b; }) />\n"
	head := "<cfcomponent>\n<cffunction name=\"f\">\n"
	tail := "</cffunction>\n</cfcomponent>\n" + closureFiller
	// "é" is two bytes and one character: the closure's tag ends near byte
	// 4300 but character 2200.
	before := head + "<!--- " + strings.Repeat("é", 2100) + " --->\n" + stmt
	src := before + tail

	if chars := len([]rune(before)); len(before) <= 4096 || chars >= 4096 {
		t.Fatalf("the closure's tag ends at byte %d, character %d; want past byte 4096 and before character 4096", len(before), chars)
	}

	assertClosureIssues(t, "Multibyte.cfc", src)
}

// TestClosureInTagCodeFollowsCFMLEngine: the bug is Adobe ColdFusion's, so
// a project whose .clif.json sets cfmlEngine to lucee (any case) gets no
// findings; adobe and unset do. The engine reaches the rule from .clif.json
// as the command-line entry points pass it, through AttachCFMLEngine.
func TestClosureInTagCodeFollowsCFMLEngine(t *testing.T) {
	src := "<cfcomponent>\n<cffunction name=\"f\">\n" + closureFiller +
		"\t<cfset ArraySort(keys, function(a, b) { return a - b; }) />\n</cffunction>\n</cfcomponent>\n"

	dir := t.TempDir()
	file := filepath.Join(dir, "Tag.cfc")

	if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		engine string
		want   int
	}{{"", 1}, {"adobe", 1}, {"Lucee", 0}} {
		resolved := config.Resolve(&config.JSON{
			CFMLEngine: tc.engine,
			Linting:    &config.Linting{Rules: map[string]string{"CLOSURE_IN_TAG_CODE": "warning"}},
		}, dir)

		runner := NewNativeRunner(DefaultRegistry, "", "test")
		AttachConfigOverrides(runner, ConfigOverridesFromResolved(resolved))
		AttachCFMLEngine(runner, resolved.CFMLEngine)

		run, err := runner.Lint(context.Background(), []string{file})
		if err != nil {
			t.Fatal(err)
		}

		got := 0

		for i := range run.Issues {
			if run.Issues[i].ID == "CLOSURE_IN_TAG_CODE" {
				got++
			}
		}

		if got != tc.want {
			t.Errorf("cfmlEngine %q: %d findings, want %d", tc.engine, got, tc.want)
		}
	}
}

func assertClosureIssues(t *testing.T, name, src string, want ...string) {
	t.Helper()

	var got []string

	issues := runNativeRuleIssues(t, name, "CLOSURE_IN_TAG_CODE", src)
	for i := range issues {
		iss := &issues[i]
		for j := range iss.Locations {
			loc := &iss.Locations[j]
			got = append(got, fmt.Sprintf("%d:%d", loc.Line, loc.Column))

			if iss.Severity != "WARNING" || loc.Message != closureInTagCodeMessage {
				t.Errorf("%s %d:%d: severity %s, message %q", name, loc.Line, loc.Column, iss.Severity, loc.Message)
			}
		}
	}

	if !slices.Equal(got, want) && (len(got) != 0 || len(want) != 0) {
		t.Errorf("%s: got %v, want %v", name, got, want)
	}
}
