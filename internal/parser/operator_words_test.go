package parser

import (
	"strings"
	"testing"
)

// TestAComparisonWordBeforeAParenIsNotACall: CFML's word operators may be
// followed by a parenthesised operand, `(a) LE (b)`, and a word read as a
// name before a '(' is a call. GT, LT, EQ and the rest were known operators;
// LE and GE, which the engine accepts as LTE and GTE, were not, so each was
// recorded as a call to a function of that name and reported unresolved.
func TestAComparisonWordBeforeAParenIsNotACall(t *testing.T) {
	words := []string{"LE", "ge", "Lte", "GTE", "xor", "EQV", "imp", "is", "contains", "mod", "does not contain", "GREATER THAN", "less than"}

	for _, w := range words {
		sources := map[string]string{
			"tag":    "<cffunction name=\"f\">\n<cfif (len(a)) " + w + " (len(b))>\n<cfset x = 1>\n</cfif>\n</cffunction>",
			"cfset":  "<cffunction name=\"f\">\n<cfset ok = (len(a)) " + w + " (len(b))>\n</cffunction>",
			"script": "component {\n function f() {\n  if ( (len(a)) " + w + " (len(b)) ) { x = 1; }\n  var ok = a " + w + " (len(b));\n  return (a) " + w + " (b);\n }\n}",
		}

		for kind, src := range sources {
			pr := ParseWithOptions(testURI, src, &ParseOptions{ExtractCalls: true})

			lens := 0

			for _, c := range pr.AllCalls() {
				if strings.Contains(strings.ToLower(w), strings.ToLower(c.FuncName)) {
					t.Errorf("%s %s: operator recorded as a call: %+v", kind, w, c)
				}

				if c.FuncName == "len" {
					lens++
				}
			}

			if lens == 0 {
				t.Errorf("%s %s: the operands' len() calls were not recorded", kind, w)
			}
		}
	}
}

// TestAMemberCallNamedLikeAnOperatorIsStillACall: the operator words are
// refused as a bare call's name, not as a method's, so `s.contains( "x" )`
// keeps its receiver and a variable named like one is still a receiver.
func TestAMemberCallNamedLikeAnOperatorIsStillACall(t *testing.T) {
	src := "component {\n function f() {\n  var a = s.contains( \"x\" );\n  b = list.is( 1 );\n  c = contains.find( 2 );\n }\n}"
	pr := ParseWithOptions(testURI, src, &ParseOptions{ExtractCalls: true})

	want := map[string]string{"contains": "s", "is": "list", "find": "contains"}

	for _, c := range pr.AllCalls() {
		if v, ok := want[c.FuncName]; ok && c.Variable == v {
			delete(want, c.FuncName)
		}
	}

	if len(want) > 0 {
		t.Errorf("member calls not recorded with their receivers: %v (calls %+v)", want, pr.AllCalls())
	}
}
