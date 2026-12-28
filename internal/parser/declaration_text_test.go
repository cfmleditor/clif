package parser

import (
	"strings"
	"testing"
)

func TestDeclarationText(t *testing.T) {
	for src, want := range map[string]string{
		"variables.¦log = new Log(); x = 1;":            "variables.log = new Log()",
		"x = 1; var ¦total = [ 1, 2 ];":                 "var total = [ 1, 2 ]",
		"function f( required string ¦title, b=1 ) {":   "required string title",
		"function f( a, numeric ¦count=max( 1, 2 ) ) {": "numeric count=max( 1, 2 )",
		"for ( var ¦item in [ 1 ] ) {":                  "var item in [ 1 ]",
		"catch ( any ¦e ) { x = 1; }":                   "any e",
		"a\n\t¦opts = {\n deep: 1 }":                    "opts = { …",
		"¦a = \"x; y\"; b = 2":                          "a = \"x; y\"",
		"¦a = 1 // why":                                 "a = 1",
		"property name=\"¦dao\" inject=\"Dao\";":        "property name=\"dao\" inject=\"Dao\"",
		"<b>x</b><cfset ¦x = \"a>b\"><cfset y = 1>":     "<cfset x = \"a>b\">",
		"<cfargument name=\"¦id\" type=\"numeric\"":     "<cfargument name=\"id\" type=\"numeric\" …",
		"¦a = \"" + strings.Repeat("é", 200) + "\"":     "a = \"" + strings.Repeat("é", 97) + " …",
		"¦": "",
	} {
		before, after, _ := strings.Cut(src, "¦")

		got, tag := DeclarationText(before+after, len(before))
		if got != want || tag != strings.HasPrefix(want, "<") {
			t.Errorf("DeclarationText(%s) = %q, %v, want %q", src, got, tag, want)
		}
	}

	if got, _ := DeclarationText("a", 5); got != "" {
		t.Errorf("past the end = %q", got)
	}
}

func TestAComparisonDeclaresNothing(t *testing.T) {
	for _, scope := range []string{"arguments", "variables", "this", "local", "session", "request"} {
		for _, op := range []string{" == ", "==", " === "} {
			compared := scope + ".st" + op + "1"

			for _, src := range []string{
				"component {\n function run() {\n  if (" + compared + ") { }\n }\n}",
				"component {\n function run() {\n  return " + compared + ";\n }\n}",
				"component {\n x = " + compared + ";\n}",
			} {
				for _, v := range ParseVars(src) {
					if v.Name == "st" {
						t.Errorf("%s declares st", src)
					}
				}
			}
		}
	}

	pr := Parse("file:///a.cfc", "component {\n function run() {\n  if ( variables.dao == new Dao() ) { }\n }\n}")
	for _, ref := range pr.FuncComponentRefs(1, 3) {
		if ref.Variable == "dao" {
			t.Errorf("a comparison types its variable: %+v", ref)
		}
	}
}
