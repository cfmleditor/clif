package parser

import (
	"strings"
	"testing"

	"go.lsp.dev/uri"
)

// this[ key ] = 1 was read as writing a variable called this, and completion
// offered it: variables.this.
func TestAWriteIntoAScopeWritesNoVariableOfItsName(t *testing.T) {
	for _, c := range []struct{ file, src, variables, this string }{
		{"A.cfc", "component {\n\tfunction f(){\n\t\tthis[ k ] = 1;\n\t\tVariables[ k ].x = 1;\n\t\targuments[ k ] = 1;\n\t\tsession[ 'u' ] = 1;\n\t\trequest[ a.b ] = 1;\n\t}\n}", "", ""},
		{"A.cfc", "component {\n\tfunction f(){\n\t\tthis.a = 1;\n\t\tb[ k ] = 1;\n\t\tc.d = 1;\n\t}\n}", "b c", "a"},
		{"tag.cfm", "<cfset attributes.a = 1><cfset caller[ attributes.r ] = 1><cfset thisTag.b = 1><cfset session[ 'c' ] = 1><cfset d[ 1 ] = 1><cfparam name=\"attributes.e\" default=\"\">", "d", ""},
		{"tag.cfm", "<cfset attributes = {}><cfset url = 1>", "attributes url", ""},
	} {
		variables, this, _ := Parse(uri.File("/"+c.file), c.src).WrittenVars()
		if got := strings.Join(variables, " "); got != c.variables {
			t.Errorf("%s: variables %q, want %q", c.src, got, c.variables)
		}

		if got := strings.Join(this, " "); got != c.this {
			t.Errorf("%s: this %q, want %q", c.src, got, c.this)
		}
	}
}

// Every scope, written by bracket or by field, in a page and in a component.
func TestNoScopeIsOfferedAsAVariable(t *testing.T) {
	for _, scope := range []string{
		"variables", "arguments", "local", "this", "server", "application", "request", "session",
		"form", "url", "cgi", "cookie", "client", "attributes", "caller", "thisTag",
	} {
		for file, src := range map[string]string{
			"/a.cfm": "<cfset " + scope + "[ k ] = 1><cfset " + strings.ToUpper(scope) + "[ 'k' ].x = 1>",
			"/A.cfc": "component {\n\tfunction f(){\n\t\t" + scope + "[ k ] = 1;\n\t}\n}",
		} {
			variables, this, _ := Parse(uri.File(file), src).WrittenVars()
			if len(variables)+len(this) > 0 {
				t.Errorf("%s: variables %q, this %q", src, variables, this)
			}
		}
	}
}
