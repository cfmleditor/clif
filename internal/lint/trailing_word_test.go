package lint

import (
	"strings"
	"testing"
)

// trailingWord is the qualifier before a dot, so a case-insensitive scope name
// such as VARIABLES must come back whole.
func TestTrailingWordKeepsUppercaseLetters(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"x = VARIABLES", "VARIABLES"},
		{"x = MyVar", "MyVar"},
		{"x = myvar", "myvar"},
		{"x = a_1", "a_1"},
		{"x = Total ", ""},
	} {
		if got := trailingWord(c.in); got != c.want {
			t.Errorf("trailingWord(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// A write through an uppercase scope name is still a write: the qualifier is
// read in full, so VARIABLES.prefix = url.p makes prefix unsafe as the
// lowercase spelling does.
func TestCFQueryParamUppercaseVariablesWriteIsSeen(t *testing.T) {
	t.Parallel()

	src := strings.Join([]string{
		`<cfcomponent>`,
		`<cfset variables.prefix = "app_">`,
		`<cffunction name="f">`,
		`<cfquery name="q">SELECT 1 FROM #variables.prefix#t</cfquery>`,
		`</cffunction>`,
		`<cffunction name="g"><cfset VARIABLES.prefix = url.p></cffunction>`,
		`</cfcomponent>`,
	}, "\n")

	if got := cfqueryParamExprsIn(t, "repo.cfc", src); len(got) != 1 {
		t.Errorf("uppercase VARIABLES write: flagged %q, want [variables.prefix]", got)
	}
}
