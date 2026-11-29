package parser

import (
	"slices"
	"testing"
)

// TestAPropertyAfterABareCallKeepsTheChain: in `f(x).context.g()` the call
// to g is made on a property of what f returns. The assignment walk recorded
// it so; the walk after a bare call stopped at the property, wherever that
// bare call stood other than an assignment's right-hand side (an argument
// list, a statement, a <cfset> or <cfif> expression), and the next loop met
// `.g()` alone and recorded a bare call to a function named g, which the
// resolver then looked for in the component and its extends chain.
func TestAPropertyAfterABareCallKeepsTheChain(t *testing.T) {
	want := []string{`$call:validate("a")`, "$property:context"}
	wantLater := []string{`$call:validate("a")`, "$property:context", `$call:getValue("f")`, "$property:more"}

	sources := map[string]string{
		"script argument":   `component { function t() { assertEquals( "x", validate("a").context.getValue("f") ); } }`,
		"script statement":  `component { function t() { validate("a").context.getValue("f"); } }`,
		"script assignment": `component { function t() { y = validate("a").context.getValue("f"); } }`,
		"script return":     `component { function t() { return validate("a").context.getValue("f"); } }`,
		"script nested":     `component { function t() { f( g( validate("a").context.getValue("f") ) ); } }`,
		"cfset argument":    "<cffunction name=\"t\">\n<cfset assertEquals(\"x\", validate(\"a\").context.getValue(\"f\")) />\n</cffunction>",
		"cfset assignment":  "<cffunction name=\"t\">\n<cfset y = validate(\"a\").context.getValue(\"f\") />\n</cffunction>",
		"cfif":              "<cffunction name=\"t\">\n<cfif validate(\"a\").context.getValue(\"f\") IS true><cfset z = 1></cfif>\n</cffunction>",
	}

	for name, src := range sources {
		pr := ParseWithOptions(testURI, src, &ParseOptions{ExtractCalls: true})

		found := false

		for _, c := range pr.AllCalls() {
			if c.FuncName != "getValue" {
				continue
			}

			found = true

			if c.Component != "" || c.Variable != "" || !slices.Equal(c.Chain, want) {
				t.Errorf("%s: getValue recorded on %q/%q with chain %q, want chain %q", name, c.Variable, c.Component, c.Chain, want)
			}
		}

		if !found {
			t.Errorf("%s: getValue was not recorded", name)
		}
	}

	// The walk goes on past the property, through every later hop.
	pr := ParseWithOptions(testURI, `component { function t() { f( validate("a").context.getValue("f").more.again() ); } }`, &ParseOptions{ExtractCalls: true})

	for _, c := range pr.AllCalls() {
		if c.FuncName == "again" && !slices.Equal(c.Chain, wantLater) {
			t.Errorf("again recorded with chain %q, want %q", c.Chain, wantLater)
		}
	}

	// An index on a property is an element of it, which no chain names: the
	// call after it is on `$any`, as it is on an assignment's right-hand side.
	for _, src := range []string{
		`component { function t() { y = validate("a").items[1].getValue("f"); } }`,
		`component { function t() { f( validate("a").items[1].getValue("f") ); } }`,
	} {
		pr := ParseWithOptions(testURI, src, &ParseOptions{ExtractCalls: true})

		for _, c := range pr.AllCalls() {
			if c.FuncName == "getValue" && (c.Component != "$any" || len(c.Chain) != 0) {
				t.Errorf("%s: getValue on %q with chain %q, want $any and no chain", src, c.Component, c.Chain)
			}
		}
	}
}
