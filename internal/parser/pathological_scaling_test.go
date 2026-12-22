package parser

import (
	"fmt"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/testutil"

	"go.lsp.dev/uri"
)

// scalesLinearly fails when eight times the input costs more than three times
// that ratio (TestScanScalesLinearly's rule): quadratic work is 64x, and a
// busy runner moves both timings together.
func scalesLinearly(t *testing.T, small, large string, run func(string)) {
	t.Helper()

	bench := func(content string) float64 {
		r := testing.Benchmark(func(b *testing.B) {
			for b.Loop() {
				run(content)
			}
		})

		return float64(r.NsPerOp())
	}

	bench(small)

	ratio := float64(len(large)) / float64(len(small))

	testutil.AssertCostRatio(t, fmt.Sprintf("%.0fx the input", ratio), ratio*3, func() (smallNs, largeNs float64) {
		return bench(small), bench(large)
	})
}

// The include scan's comment reader searched for the next close again after
// every nested open, so a comment nested N deep read its body N times: 200,000
// levels hung indexing. Includes are read by the document walk now, through
// skipTagComment.
func TestNestedCommentEndScalesLinearly(t *testing.T) {
	nested := func(n int) string { return strings.Repeat("<!--- ", n) + strings.Repeat(" --->", n) }

	scalesLinearly(t, nested(2000), nested(16000), func(s string) { _ = IncludeSites(s + `<cfinclude template="a.cfm">`) })
}

// Each call in a <cfset> with no span was found by rescanning the whole
// expression, so an expression of thousands of them was quadratic and hung the
// parse; maxOriginScan bounds it. A comment between a name and its parenthesis
// is what leaves a call without one, and the names differ because a rescan
// stops at the second call of the name it looks for. Without the bound the
// large page takes seconds. The unclosed interpolations are what hung it first;
// the nesting limit stops those now.
func TestATagExpressionOfManyCallsScalesLinearly(t *testing.T) {
	for name, page := range map[string]func(n int) string{
		"unclosed interpolations": func(n int) string { return `<cfset x = "` + strings.Repeat(`#a(""`, n) + `">` },
		"calls with no span": func(n int) string {
			var b strings.Builder

			b.WriteString("<cfset x = [")

			for i := range n {
				fmt.Fprintf(&b, "a%d/**/(1), ", i)
			}

			b.WriteString("1]>")

			return b.String()
		},
	} {
		t.Run(name, func(t *testing.T) {
			scalesLinearly(t, page(1000), page(8000), func(s string) {
				_ = ParseWithOptions(uri.File("/x/p.cfm"), s, &ParseOptions{ExtractCalls: true, ScanAllScopes: true})
			})
		})
	}
}

// The Application.cfc walk skips each method the parse finds by stepping its
// scanner to the method's end, and reads the methods once for the file: a
// constructor of many methods, each beside an assignment, is read in one pass.
func TestTheMappingWalkOverManyMethodsScalesLinearly(t *testing.T) {
	app := func(n int) string {
		var b strings.Builder

		b.WriteString("component {\n")

		for i := range n {
			b.WriteString("\tthis.mappings[\"/m\"] = \"/m\";\n\tfunction f() { if ( a ) { b = \"}\"; } }\n")

			if i%2 == 0 {
				b.WriteString("\tfunction g();\n")
			}
		}

		b.WriteString("}\n")

		return b.String()
	}

	scalesLinearly(t, app(500), app(4000), func(s string) {
		_ = ApplicationSources("/app/Application.cfc", nil, func(string) ([]byte, error) { return []byte(s), nil }, nil)
	})
}
