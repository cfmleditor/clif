package formatter

import (
	"strings"
	"testing"
)

// A comment in a statement's header, or between its parts, was deleted.
func TestCommentsAnywhereInAStatementAreKept(t *testing.T) {
	for _, stmt := range []string{
		`while ( a /* c1 */ ) /* c2 */ { x(); }`,
		`do /* c1 */ { x(); } /* c2 */ while ( a );`,
		`for ( var i = 0 /* c1 */; i < 3; i++ ) /* c2 */ { x(); }`,
		`for ( var i = 0, /* c1 */ j = 1; i < 3; i++ ) { x(); }`,
		`for ( ;; ) /* c1 */ { x(); }`,
		`for ( var k in o ) /* c1 */ { x(); }`,
		`switch ( a ) /* c1 */ { case 1: x(); }`,
		`try /* c1 */ { x(); } catch ( any e ) /* c2 */ { y(); } finally /* c3 */ { z(); }`,
		`y = a ? /* c1 */ 1 : 2;`,
		`y = a ? 1 /* c1 */ : 2;`,
		`throw /* c1 */ e;`,
		`while ( a ) { break /* c1 */; }`,
		`while ( a ) { continue /* c1 */; }`,
		`f( 1, /* c1 */ 2 );`,
		`f( 1 /* c1 */, 2 );`,
		"while ( a ) // c1\n\t\t{ x(); }",
	} {
		out := formatStable(t, "component {\n\tfunction go() {\n\t\t"+stmt+"\n\t}\n}\n")

		for _, c := range []string{"c1", "c2", "c3"} {
			if got, want := strings.Count(out, c), strings.Count(stmt, c); got != want {
				t.Errorf("%s\n%s is there %d times, want %d:\n%s", stmt, c, got, want, out)
			}
		}
	}
}

func TestARestParameterIsKept(t *testing.T) {
	for _, src := range []string{
		"x = function( a, ...rest ) { return rest; };",
		"x = ( required a, ...rest ) => { return rest; };",
	} {
		if out := formatStable(t, "component {\n\tfunction go() {\n\t\t"+src+"\n\t}\n}\n"); !strings.Contains(out, "a, ...rest") {
			t.Errorf("%s became:\n%s", src, out)
		}
	}
}

// Each format added blank lines after a tag that the source does not close.
func TestAnUnclosedTagIsFollowedByNoAddedBlankLine(t *testing.T) {
	const src = "<cffunction name=\"go\">\n\t<cfprocessingdirective preserveCase=\"true\">\n\t<cfset x = 1>\n\t<cfset y = 1>\n</cffunction>\n"

	if out := formatStable(t, src); strings.Contains(out, "\n\n\n") || strings.Contains(out, "</cfprocessingdirective>") {
		t.Errorf("got:\n%s", out)
	}
}

// The break before an operator left the space that stood before it.
func TestABrokenConditionHasNoSpaceAtTheEndOfALine(t *testing.T) {
	const src = "component {\n\tfunction go() {\n\t\tif ( aLongConditionName == \"one and two\" && anotherLongConditionName == \"a value\" || yetAnotherConditionName == \"another value\" && theLastConditionName == \"x\" ) {\n\t\t\tx();\n\t\t}\n\t}\n}\n"

	out := formatStable(t, src)
	broken := false

	for line := range strings.SplitSeq(out, "\n") {
		broken = broken || strings.HasPrefix(strings.TrimSpace(line), "&& ")

		if strings.TrimRight(line, " \t") != line {
			t.Errorf("%q ends in a space", line)
		}
	}

	if !broken {
		t.Errorf("the condition was not broken:\n%s", out)
	}
}

// A short last call of a chain was broken over three lines, its length measured
// with the lines before it.
func TestAShortCallAfterABrokenOneStaysOnItsLine(t *testing.T) {
	const src = "component {\n\tfunction go() {\n\t\texpect( calculateSomething( \"a long first argument of the call\", \"a long second argument of the call\", \"a third\", \"a fourth\" ) ).toBe( 3 );\n\t}\n}\n"

	if out := formatStable(t, src); !strings.Contains(out, "toBe(3)") && !strings.Contains(out, "toBe( 3 )") {
		t.Errorf("got:\n%s", out)
	}
}
