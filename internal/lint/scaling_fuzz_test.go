package lint

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/testutil"

	"github.com/cfmleditor/clif/internal/lint/report"
)

// assertLinearScaling fails when 8x the input takes more than 24x as long
// (quadratic work is ~64x). Mirrors internal/parser/pathological_scaling_test.go.
func assertLinearScaling(t *testing.T, small, large string, run func(string)) {
	t.Helper()

	measure := func(s string) float64 {
		r := testing.Benchmark(func(b *testing.B) {
			for range b.N {
				run(s)
			}
		})

		return float64(r.NsPerOp())
	}

	// Warm up once before measuring.
	run(small)
	run(large)

	testutil.AssertCostRatio(t, "8x the input", 24, func() (tSmall, tLarge float64) {
		return measure(small), measure(large)
	})
}

// everyRuleRunner runs every registered rule, the opt-in ones too, with
// parameters for those that do nothing without them.
func everyRuleRunner(version string) *NativeRunner {
	runner := NewNativeRunner(DefaultRegistry, "", version)
	runner.SetConfigOverrides(ConfigOverrides{
		Includes: DefaultRegistry.Codes(),
		Parameters: map[string]any{
			"HardcodedPermissionChecker.attributes":  "cf*@permission,*@access,cf:*@role",
			"SSRFChecker.requestReachableComponents": "*",
		},
	})

	return runner
}

func runAllNativeRulesOnSource(t *testing.T, name, content string) {
	t.Helper()

	runner := everyRuleRunner("scaling")

	if _, err := runner.LintContent(context.Background(), []report.Source{{Path: name, Content: []byte(content)}}); err != nil {
		t.Fatalf("LintContent(%s): %v", name, err)
	}
}

// TestNativeLintScalesLinearly verifies that running all registered native lint
// rules stays O(N) (no quadratic blowup) on large inputs with many functions,
// query loops, and comments/interpolations.
func TestNativeLintScalesLinearly(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping scaling benchmark under -short")
	}

	makeManyFunctions := func(n int) string {
		var b strings.Builder

		b.WriteString("component output=\"false\" hint=\"test\" {\n")

		for i := range n {
			fmt.Fprintf(&b, "\tpublic numeric function fn%d(required numeric x%d) output=\"false\" hint=\"h\" {\n", i, i)
			fmt.Fprintf(&b, "\t\tvar localVal = arguments.x%d + 1;\n", i)
			fmt.Fprintf(&b, "\t\treturn localVal;\n")
			b.WriteString("\t}\n")
		}

		b.WriteString("}\n")

		return b.String()
	}

	makeManyQueryLoops := func(n int) string {
		var b strings.Builder

		b.WriteString("<cfcomponent output=\"false\" hint=\"test\">\n<cffunction name=\"run\" output=\"false\" returntype=\"void\" hint=\"h\">\n")

		for i := range n {
			fmt.Fprintf(&b, "<cfloop query=\"local.q%d\"><cfoutput>#col%d#</cfoutput></cfloop>\n", i, i)
		}

		b.WriteString("</cffunction>\n</cfcomponent>\n")

		return b.String()
	}

	t.Run("ManyFunctionsAllRules", func(t *testing.T) {
		assertLinearScaling(t, makeManyFunctions(50), makeManyFunctions(400), func(s string) {
			runAllNativeRulesOnSource(t, "ManyFunctions.cfc", s)
		})
	})

	t.Run("ManyQueryLoopsAllRules", func(t *testing.T) {
		assertLinearScaling(t, makeManyQueryLoops(50), makeManyQueryLoops(400), func(s string) {
			runAllNativeRulesOnSource(t, "ManyQueryLoops.cfc", s)
		})
	})
}

// FuzzNativeLint throws arbitrary/malformed byte streams at every registered
// native lint rule (both .cfc and .cfm) to ensure zero panics and zero
// non-advancing loops.
func FuzzNativeLint(f *testing.F) {
	seeds := []string{
		`component { function f(a) { x = 1; path &= '/'; } }`,
		`<cfcomponent><cffunction name="f"><cfquery name="q">SELECT * FROM t WHERE id=#id#</cfquery></cffunction></cfcomponent>`,
		`<!--- unclosed comment`,
		`/* unclosed block comment @CFLintIgnore MISSING_VAR`,
		`<cfoutput>###unclosed###</cfoutput>`,
		`component { function f() { {{{[[[((("unclosed`,
		`<cfif a && !b || c && d || !e && f><cfset x = { a = 1, b: 2 }></cfif>`,
		`<cfloop query="q"><cfoutput query="q2">#col#`,
	}

	seeds = append(seeds,
		`<script>/* x <cfset a <input a=">" window.open(x </script>`,
		`component { remote function f(required string u) { cfhttp(url="#u#"); evaluate("#url.x#"); } }`,
		`<cffile action="upload" destination="#expandPath('.')#"><cfinclude template="#url.page#">`,
		`x = 1; // cflint ignore:MISSING_VAR`,
		"<cfscript>\nhttp url=foo( \"x\";\n</cfscript>",
	)

	for _, s := range seeds {
		f.Add(s)
	}

	runner := everyRuleRunner("fuzz")

	f.Fuzz(func(t *testing.T, src string) {
		if len(src) > 64*1024 {
			return
		}

		for _, name := range []string{"FuzzTest.cfc", "fuzzTest.cfm"} {
			if _, err := runner.LintContent(context.Background(), []report.Source{{Path: name, Content: []byte(src)}}); err != nil {
				t.Fatalf("LintContent(%s): %v", name, err)
			}
		}
	})
}
