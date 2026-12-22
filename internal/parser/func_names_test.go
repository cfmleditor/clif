package parser

import (
	"fmt"
	"strings"
	"testing"

	"go.lsp.dev/uri"
)

// TestFuncsNamed holds the lookup by name to the file's functions in order, in
// any letter case, in a file short enough to read through and one that is
// indexed.
func TestFuncsNamed(t *testing.T) {
	for _, others := range []int{0, 3 * maxFuncScan} {
		var b strings.Builder

		b.WriteString("component {\n  function twice(a) {}\n")

		for i := range others {
			fmt.Fprintf(&b, "  function other%d(b%d) {}\n", i, i)
		}

		b.WriteString("  function TWICE(c) {}\n}\n")

		pr := Parse(uri.URI("file:///T.cfc"), b.String())

		var args []string
		for f := range pr.FuncsNamed("Twice") {
			args = append(args, f.Arguments[0].Name)
		}

		if got := strings.Join(args, ","); got != "a,c" {
			t.Errorf("%d others: FuncsNamed gave the functions taking %q, want a,c", others, got)
		}

		if f := pr.FuncNamed("twice"); f == nil || f.Arguments[0].Name != "a" {
			t.Errorf("%d others: FuncNamed gave %v, want the first", others, f)
		}

		if f := pr.FuncNamed("none"); f != nil {
			t.Errorf("%d others: FuncNamed(none) = %v", others, f)
		}

		if !pr.mayBeArgument("C") || others > 0 && pr.mayBeArgument("none") {
			t.Errorf("%d others: mayBeArgument is wrong", others)
		}
	}
}

// TestInnermostCallAroundAgreesWithAScan holds the indexed search to a look at
// every call, for each place a callback starts in nested and sibling calls.
func TestInnermostCallAroundAgreesWithAScan(t *testing.T) {
	src := `component { function f(a) {
  a.each( function( x ){ x.go( b( function(){ c( 1 ); } ) ); d( e( 2 ), function(){ g(); } ); } );
  h().map( ( y ) => y.i() ).filter( ( z ) => z.j( k( 3 ) ) );
  l( m( function(){ n(); }, o() ) );
} }`
	pr := ParseWithOptions(uri.URI("file:///T.cfc"), src, &ParseOptions{ExtractCalls: true})
	calls := pr.AllCalls()

	if len(calls) < 10 {
		t.Fatalf("only %d calls read", len(calls))
	}

	for from := range len(src) {
		for _, to := range []int{from + 1, from + 9, from + 40} {
			var want *CallSite

			for i := range calls {
				c := &calls[i]
				if c.HasSpan && int(c.StartByte) < from && int(c.EndByte) >= to && (want == nil || c.EndByte-c.StartByte < want.EndByte-want.StartByte) {
					want = c
				}
			}

			got := pr.InnermostCallAround(from, to)
			if (got == nil) != (want == nil) || got != nil && (got.StartByte != want.StartByte || got.EndByte != want.EndByte) {
				t.Fatalf("InnermostCallAround(%d, %d) = %v, want %v", from, to, got, want)
			}
		}
	}
}
