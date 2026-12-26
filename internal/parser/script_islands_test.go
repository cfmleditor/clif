package parser

import (
	"strings"
	"testing"
	"time"
)

// TestScriptQueriesAreFoundByTheirStatement: an island is SQL when it is the
// body of a query statement, whatever stands before that or in its attributes.
func TestScriptQueriesAreFoundByTheirStatement(t *testing.T) {
	for src, want := range map[string]string{
		`query name="q" {~~~select 1~~~}`:                                `query name="q"`,
		`query {~~~select 1~~~}`:                                         "query",
		"// read; it\n/* now */ query name=\"q\" {~~~a~~~}":              `query name="q"`,
		`x = 1` + "\n" + `query name="q" {~~~a~~~}`:                      `query name="q"`,
		`query name="q" params=[ { value: 1 }, { value: 2 } ] {~~~a~~~}`: `query name="q" params=[ { value: 1 }, { value: 2 } ]`,
		`query name="q" params={ a: 1 } {~~~a~~~}`:                       `query name="q" params={ a: 1 }`,
		`query name="q" {} {~~~<b>~~~}`:                                  "",
		`query name="q"; if (x) {~~~<b>~~~}`:                             "",
		`query function f() {~~~<b>~~~}`:                                 "",
		`function query() {~~~<b>~~~}`:                                   "",
		`x.query = 1; if (y) {~~~<b>~~~}`:                                "",
		`query name="q" { if (x) {~~~<b>~~~} }`:                          "",
		`}}) ] ~~~<b>~~~`:                                                "",
	} {
		islands := scriptIslands(strings.ReplaceAll(src, "~~~", "```"))
		if len(islands) != 1 || islands[0].query != want {
			t.Errorf("%s: %+v, want one, the body of %q", src, islands, want)
		}
	}

	if got := scriptIslands("x = \"```a```\"; // ```\nfoo(); ```open"); got != nil {
		t.Errorf("islands %v in strings, comments and unclosed", got)
	}
}

// TestAQueryWithParamsIsNoCode: the calls in its SQL were read as CFML's.
func TestAQueryWithParamsIsNoCode(t *testing.T) {
	src := "function a( total ) {\n// all; of it\nquery name=\"local.q\" params=[ { value: 1 } ] {\n```\nselect nope(x) from t where a = #known( total )#\n```\n}\n}"

	regions := ScriptRegions(src)
	if len(regions) != 1 || strings.Contains(regions[0].Text, "nope") || !strings.Contains(regions[0].Text, "known( total )") {
		t.Errorf("read as %+v", regions)
	}
}

func TestScriptIslandsAreReadInOnePass(t *testing.T) {
	src := strings.Repeat("query name=\"q\" params=[ { a: 1 } ] {```select 1```}\n```<b>```;\n", 20000)
	start := time.Now()

	if got := len(scriptIslands(src)); got != 40000 {
		t.Fatalf("%d islands", got)
	}

	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("took %v", took)
	}
}
