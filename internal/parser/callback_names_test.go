package parser

import (
	"strings"
	"testing"
	"time"
)

// Each function is read once for its callbacks, however many calls ask.
func TestDeclaresForReadsAFunctionOnce(t *testing.T) {
	ask := func(n int) time.Duration {
		pr := ParseWithOptions("file:///A.cfc", "component {\nfunction f( list ) {\nvar fn = list.pick;\n"+
			strings.Repeat("list.each( function( item ) { fn( item ); } );\nfn( 1 );\n", n)+"}\n}\n", &ParseOptions{ExtractCalls: true})
		scope := pr.FuncScopeAt(10)
		calls := pr.CallsNamed("fn")
		best := time.Hour

		if len(calls) != 2*n {
			t.Fatalf("%d calls, want %d", len(calls), 2*n)
		}

		for range 3 {
			pr.callbacks = nil
			start := time.Now()

			for _, call := range calls {
				if !pr.DeclaresFor(&call, scope, "fn") {
					t.Fatal("fn is the function's own")
				}

				if call.HasSpan && call.Line%2 == 0 && pr.DeclaresFor(&call, scope, "item") {
					t.Fatalf("item, on line %d, is not", call.Line)
				}
			}

			best = min(best, time.Since(start))
		}

		return best
	}

	small, large := ask(250), ask(2000)
	if large > 40*small && large > 500*time.Millisecond {
		t.Errorf("8 times the calls took %v, from %v", large, small)
	}
}
