package parser

import "testing"

func TestOutlineDue(t *testing.T) {
	const script = "component {\n\tfunction one(\n\t\trequired a,\n\t\tstruct b = {}\n\t){\n\t\treturn abc;\n\t}\n}\n"

	const tags = "<cfcomponent>\n<cffunction name=\"one\">\n<cfargument name=\"a\">\n<cfset x = 1>\n</cffunction>\n</cfcomponent>\n"

	for _, c := range []struct {
		name, src, text   string
		line, char, until int
		due               bool
	}{
		{"a word in the body", script, "d", 5, 12, 12, false},
		{"a brace in the body", script, "}", 5, 12, 12, true},
		{"a brace taken away", script, "", 3, 13, 14, true},
		{"an argument's name", script, "bc", 2, 12, 12, true},
		{"an argument after a struct default", script, " ", 3, 15, 15, true},
		{"beside a nested function", "component {\n function f(){\n  x = 1; function g(){ }\n }\n}\n", "\n", 2, 2, 2, true},
		{"a tag's argument", tags, "b", 2, 19, 19, true},
		{"another tag's value", tags, "2", 3, 11, 11, false},
	} {
		pr := ParseWithOptions("file:///t.cfc", c.src, &ParseOptions{Shallow: true})

		if kind := pr.ApplyEdit(c.line, c.char, c.line, c.until, c.text); kind != EditInFunc {
			t.Fatalf("%s: the edit was not inside the function", c.name)
		}

		if got := pr.OutlineDue(); got != c.due {
			t.Errorf("%s: OutlineDue = %v, want %v", c.name, got, c.due)
		}

		pr.ApplyFullReplace(pr.Content)

		if pr.OutlineDue() {
			t.Errorf("%s: still due after a reparse", c.name)
		}
	}
}

func TestOutlineSettled(t *testing.T) {
	for src, want := range map[string]bool{
		"component { function f(){ x = \"}\"; } }":                      true,
		"component { function f(){ if( a ){ } }":                        false,
		"component { function f(){ } } }":                               false,
		"component { function f(){ /* } }":                              false,
		"<cfcomponent><cffunction name=\"f\"></cffunction>":             true,
		"<cfcomponent><cffunction name=\"f\"></cfcomponent>":            false,
		"<cfcomponent><!--- <cffunction name=\"f\"></cffunction>":       false,
		"<cfcomponent><!--- a ---><cffunction name=\"f\"></cffunction>": true,
	} {
		pr := ParseWithOptions("file:///t.cfc", src, &ParseOptions{Shallow: true})
		if got := pr.OutlineSettled(); got != want {
			t.Errorf("%q: OutlineSettled = %v, want %v", src, got, want)
		}
	}
}
