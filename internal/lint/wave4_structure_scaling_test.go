package lint

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestCheckScriptSwitchDefaultNestedAndScaling(t *testing.T) {
	src := `component {
		function f(x, y) {
			switch (x) {
				case 1:
					switch (y) {
						case 2: break;
					}
					break;
				default:
					break;
			}
		}
	}`

	fc := &FileContext{Path: "test.cfc", Content: []byte(src)}
	issues := checkNoDefaultInsideSwitch(fc)

	if len(issues) != 1 {
		t.Fatalf("expected 1 issue for inner switch missing default, got %d", len(issues))
	}

	// Scaling: 1,000 nested unclosed switches.
	big := "component {\nfunction f(x) {\n" + strings.Repeat("switch (x) { case 1: ", 1000) + "\n}\n}\n"
	bigFC := &FileContext{Path: "big.cfc", Content: []byte(big)}

	start := time.Now()
	bigIssues := checkNoDefaultInsideSwitch(bigFC)
	elapsed := time.Since(start)

	if len(bigIssues) != 1000 {
		t.Fatalf("expected 1000 issues, got %d", len(bigIssues))
	}

	if elapsed > 1*time.Second {
		t.Fatalf("checkNoDefaultInsideSwitch took %v on 1000 nested switches; expected O(T)", elapsed)
	}
}

func TestCheckOutputAttrScalesWithManyFunctionsAndExprTags(t *testing.T) {
	const count = 400

	var b strings.Builder

	b.WriteString("<cfcomponent>\n")

	for i := range count {
		fmt.Fprintf(&b, "<cfset x%d = %d>\n", i, i)
		fmt.Fprintf(&b, "<cffunction name=\"f%d\"></cffunction>\n", i)
	}

	b.WriteString("</cfcomponent>\n")

	fc := &FileContext{Path: "many.cfc", Content: []byte(b.String())}

	start := time.Now()
	issues := checkOutputAttr(fc)
	elapsed := time.Since(start)

	if len(issues) != count {
		t.Fatalf("expected %d missing-output issues, got %d", count, len(issues))
	}

	if elapsed > 1*time.Second {
		t.Fatalf("checkOutputAttr took %v on %d functions; expected O(F + E)", elapsed, count)
	}
}
