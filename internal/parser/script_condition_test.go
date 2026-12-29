package parser

import (
	"slices"
	"strings"
	"testing"

	"go.lsp.dev/uri"
)

func TestIsLoopCondition(t *testing.T) {
	for src, want := range map[string]bool{
		`loop condition="@" {}`:                           true,
		`x = 1; loop label="a" condition = '@' {}`:        true,
		`cfloop( condition = "@" ) {}`:                    true,
		`cfloop( index: "i", condition: "@" ) {}`:         true,
		"LOOP\n\tcondition=\"@\" {}":                      true,
		`<cfloop condition="@">`:                          true,
		`<cfwhile condition="@">`:                         true,
		`while condition="@";`:                            false,
		`http condition="@";`:                             false,
		`loop array=y item="i" {} http condition="@";`:    false,
		`f( loop = 1, condition = "@" );`:                 false,
		`myloop( condition = "@" );`:                      false,
		`x.loop( condition = "@" );`:                      false,
		`loop precondition="@" {}`:                        false,
		`condition = "@";`:                                false,
		`loop list="@" {}`:                                false,
		strings.Repeat(" ", 600) + `x; condition = "@"; `: false,
	} {
		at := strings.Index(src, "@") - 1
		if got := IsLoopCondition(src, at); got != want {
			t.Errorf("%s: %v", src, got)
		}
	}

	if IsLoopCondition(`"x"`, 0) {
		t.Error("a string alone is a loop's condition")
	}
}

// The calls of a condition in script, or of a <cfwhile>'s, are recorded once,
// each where it is.
func TestScriptLoopConditionCalls(t *testing.T) {
	for src, want := range map[string][]string{
		`<cfwhile condition="it.hasNext()"></cfwhile>`:                           {"hasNext"},
		`<cfwindow title="it.hasNext()">`:                                        nil,
		`<cfscript>loop condition="it.hasNext()" { it.x(); }</cfscript>`:         {"hasNext", "x"},
		`<cfscript>cfloop( condition = "a.one() and #b.two()#" ) { }</cfscript>`: {"one", "two"},
		`<cfscript>http condition="it.hasNext()";</cfscript>`:                    nil,
		`<cfscript>x = new "#svc.path()#"();</cfscript>`:                         {"path"},
	} {
		content := "<cfset a = 1>\n" + src
		pr := ParseWithOptions(uri.File("/a.cfm"), content, &ParseOptions{ExtractCalls: true})

		var got []string

		for i := range pr.Calls {
			c := &pr.Calls[i]
			if c.FuncName == "cfloop" {
				continue
			}

			got = append(got, c.FuncName)

			if at := int(c.StartByte); !c.HasSpan || !strings.HasPrefix(content[at:], c.FuncName) || c.Line != 1 {
				t.Errorf("%s: %s is placed at %d on line %d", src, c.FuncName, at, c.Line)
			}
		}

		slices.Sort(got)

		if !slices.Equal(got, want) {
			t.Errorf("%s: calls %v, want %v", src, got, want)
		}
	}
}

// Find references reads what a rename does.
func TestOccurrencesInEveryExpression(t *testing.T) {
	for src, want := range map[string]int{
		`<cfscript>rows = 1; x = function( a = count( rows ) ){ return rows; };</cfscript>`: 3,
		`<cfscript>rows = 1; x = ( a = rows ) => { return rows; };</cfscript>`:              3,
		`<cfscript>rows = 1; x = function( a = 1, rows = 2 ){ return rows; };</cfscript>`:   1,
		`<cfscript>rows = 1; x = ( rows ) => { return rows; };</cfscript>`:                  1,
		`<cfscript>rows = 1; x = rows => { return rows; };</cfscript>`:                      1,
		`<cfscript>rows = 1; loop condition="rows lt 3" { rows++; }</cfscript>`:             3,
		`<cfset rows = 1><cfwhile condition="rows lt 3"></cfwhile>`:                         2,
		`<cfset rows = 1><cfloop from=1 to=#f( rows, rows )# index="i"></cfloop>`:           3,
		`<cfset rows = 1><cfheader name="a" value=x#rows#y>`:                                2,
		`<cfset rows = 1><cfoutput><script>var a = "#rows#", rows;</script></cfoutput>`:     2,
		`<cfset rows = 1><script>var a = "#rows#";</script>`:                                1,
	} {
		if got := len(FindVariableOccurrences(src, "rows", ScopeVariables, nil, nil, nil, false)); got != want {
			t.Errorf("%s: %d uses, want %d", src, got, want)
		}
	}
}
