package parser

import (
	"slices"
	"strings"
	"testing"

	"go.lsp.dev/uri"
)

// A <cfloop>'s condition is an expression, in hashes or not, and each of its
// calls is counted once, where it is.
func TestLoopConditionCalls(t *testing.T) {
	for src, want := range map[string][]string{
		`<cfloop condition="it.hasNext()">`:                        {"hasNext"},
		`<cfloop condition="#it.hasNext()#">`:                      {"hasNext"},
		`<cfloop condition="a.one() and #b.two()#">`:               {"one", "two"},
		"<cfloop\n condition = 'not a.one()' index=\"#b.two()#\">": {"one", "two"},
		`<cfloop condition="i lt 3">`:                              nil,
		`<cfloop condition="">`:                                    nil,
		`<cfloop condition>`:                                       nil,
		`<cfloop array="a.one()" index="i">`:                       nil,
		`<cflock condition="a.one()">`:                             nil,
	} {
		content := "<cfset a = 1>\n" + src + "</cfloop>"
		pr := ParseWithOptions(uri.File("/a.cfm"), content, &ParseOptions{ExtractCalls: true})

		var got []string

		for i := range pr.Calls {
			c := &pr.Calls[i]
			got = append(got, c.FuncName)

			if at := int(c.StartByte); !c.HasSpan || !strings.HasPrefix(content[at:], c.FuncName) || int(c.Line) != strings.Count(content[:at], "\n") {
				t.Errorf("%s: %s is placed at %d on line %d", src, c.FuncName, at, c.Line)
			}
		}

		slices.Sort(got)

		if !slices.Equal(got, want) {
			t.Errorf("%s: calls %v, want %v", src, got, want)
		}
	}
}
