package parser

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestTagParserComponentRefsIndexMatchesLinear(t *testing.T) {
	var b strings.Builder

	b.WriteString("<cfcomponent>\n")

	// Exceed refIndexThreshold (16) at global scope.
	for i := range 25 {
		fmt.Fprintf(&b, "<cfset g%d = createObject(\"component\", \"app.Global%d\")>\n", i, i)
	}

	b.WriteString("<cffunction name=\"work\">\n")

	// Exceed refIndexThreshold (16) inside function scope, plus a reassigned var.
	for i := range 25 {
		fmt.Fprintf(&b, "<cfset var l%d = createObject(\"component\", \"app.Local%d\")>\n", i, i)
	}

	b.WriteString("<cfset var dup = createObject(\"component\", \"app.First\")>\n")
	b.WriteString("<cfset dup = createObject(\"component\", \"app.Second\")>\n")
	b.WriteString("<cfset l24.runLocal()>\n")
	b.WriteString("<cfset g24.runGlobal()>\n")
	b.WriteString("<cfset dup.ambiguous()>\n")
	b.WriteString("</cffunction>\n</cfcomponent>\n")

	res := ParseWithOptions("file:///test.cfc", b.String(), &ParseOptions{ExtractCalls: true})

	got := map[string]string{}

	for _, sc := range res.Scopes {
		for _, c := range res.FuncCalls(sc.Start, sc.End) {
			got[c.FuncName] = c.Component
		}
	}

	if got["runLocal"] != "app.Local24" {
		t.Fatalf("runLocal Component = %q, want %q", got["runLocal"], "app.Local24")
	}

	if got["runGlobal"] != "app.Global24" {
		t.Fatalf("runGlobal Component = %q, want %q", got["runGlobal"], "app.Global24")
	}

	if got["ambiguous"] != "" {
		t.Fatalf("ambiguous Component = %q, want empty for multi-assigned var", got["ambiguous"])
	}
}

func TestTagParserScalesWithManyComponentRefsAndCalls(t *testing.T) {
	const count = 1500

	var b strings.Builder

	b.WriteString("<cfcomponent>\n<cffunction name=\"big\">\n")

	for i := range count {
		fmt.Fprintf(&b, "<cfset var svc%d = createObject(\"component\", \"app.Svc%d\")>\n", i, i)
	}

	for i := range count {
		fmt.Fprintf(&b, "<cfset svc%d.run()>\n", i)
	}

	b.WriteString("</cffunction>\n</cfcomponent>\n")

	start := time.Now()
	res := ParseWithOptions("file:///big.cfc", b.String(), &ParseOptions{ExtractCalls: true})
	elapsed := time.Since(start)

	if elapsed > 5*time.Second {
		t.Fatalf("ParseFileWithCalls took %v for %d refs + calls; expected linear scaling", elapsed, count)
	}

	var matched int

	for _, sc := range res.Scopes {
		for _, c := range res.FuncCalls(sc.Start, sc.End) {
			if c.FuncName == "run" && strings.HasPrefix(c.Component, "app.Svc") {
				matched++
			}
		}
	}

	if matched != count {
		t.Fatalf("matched %d attributed calls, want %d", matched, count)
	}
}
