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
		{"an array's end", script, "]", 5, 12, 12, true},
		{"a call's end", script, ")", 5, 12, 12, true},
		{"a hash in a string", "component {\n function f(){\n  x = \"a \" & g( \"}\" ) & \"b\";\n }\n}\n", "#", 2, 8, 8, true},
		{"the backticks of SQL", script, "```", 5, 12, 12, true},
		{"a brace taken away", script, "", 3, 13, 14, true},
		{"an argument's name", script, "bc", 2, 12, 12, true},
		{"an argument after a struct default", script, " ", 3, 15, 15, true},
		{"beside a nested function", "component {\n function f(){\n  x = 1; function g(){ }\n }\n}\n", "\n", 2, 2, 2, true},
		{"a tag's argument", tags, "b", 2, 19, 19, true},
		{"another tag's value", tags, "2", 3, 11, 11, false},
		{"function written before a name", "component {\n function f(){\n  x = 1;\n g(){ }\n }\n}\n", "function ", 3, 1, 1, true},
		{"the end of the word function", "component {\n function f(){\n  x = 1;\n functio g(){ }\n }\n}\n", "n", 3, 8, 8, true},
		{"cfscript misspelt", "<cfcomponent>\n<cffunction name=\"f\">\n<cfscript>\n</cffunction>\n</cfcomponent>", "", 2, 4, 5, true},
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
		"component { function f(){ a = [ 1; } }":                        false,
		"component { function f(){ foo( 1; } }":                         false,
		"component { function f(){ foo( [ 1 ] ); } }":                   true,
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

// A file whose comments or braces never paired up is settled when it is back to
// how it was, or its outline would wait for the next save.
func TestOutlineSettledInATextThatNeverPairedUp(t *testing.T) {
	const src = "<cfcomponent>\n<!-- note --->\n<cffunction name=\"f\">\n<cfset x = 1>\n</cffunction>\n</cfcomponent>\n"

	pr := ParseWithOptions("file:///t.cfc", src, &ParseOptions{Shallow: true})

	for _, c := range []struct {
		text         string
		start, until int
		want         bool
	}{
		{"<!--- <!---", 11, 11, false},
		{"", 11, 22, true},
	} {
		if kind := pr.ApplyEdit(3, c.start, 3, c.until, c.text); kind != EditInFunc {
			t.Fatal("the edit was not inside the function")
		}

		if !pr.OutlineDue() || pr.OutlineSettled() != c.want {
			t.Errorf("after %q: due %v, settled %v, want %v", c.text, pr.OutlineDue(), pr.OutlineSettled(), c.want)
		}
	}
}
