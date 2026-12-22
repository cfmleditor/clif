package parser

import (
	"strings"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/testutil"
)

// A bracket in a string does not count when deciding whether a quote opens one.
func TestFollowup_BracketInAStringInAnUnquotedValue(t *testing.T) {
	for _, tag := range []string{
		`<cfset x=replace(y,")",">")>`,
		`<cfset x=replace(y,")",">") z="1">`,
		`<cfset x=f("]","}",">")>`,
	} {
		if got := ReadMarkupTag(tag, len("<cfset"), nil); got != len(tag)-1 {
			t.Errorf("%s ends at %d, want %d", tag, got, len(tag)-1)
		}
	}
}

// Reading a long unquoted value takes time in its length, not its square:
// eight times the value must not cost far more than eight times as much.
func TestFollowup_LongUnquotedValueIsLinear(t *testing.T) {
	// Each size is read until the time is long enough for any clock to
	// measure: Windows' steps are coarser than one read of the small one. The
	// fastest of five windows is the cost: a runner that pauses the test can
	// only slow a window down, and one 100ms window of the large size, about
	// ten reads, failed at 41x on macOS and Windows runners when one read was
	// held up. A read that is not linear is slow in every window.
	cost := func(entries int) time.Duration {
		tag := "<cfset data=[" + strings.Repeat(`{"a":"1","b":"2"},`, entries) + "1]>"
		best := time.Duration(1<<63 - 1)

		for range 5 {
			reads := 0

			start := time.Now()
			for time.Since(start) < 20*time.Millisecond {
				if got := ReadMarkupTag(tag, len("<cfset"), nil); got != len(tag)-1 {
					t.Fatalf("ends at %d, want %d", got, len(tag)-1)
				}

				reads++
			}

			best = min(best, time.Since(start)/time.Duration(reads))
		}

		return best
	}

	testutil.AssertCostRatio(t, "8x the entries", 3*8, func() (small, large float64) {
		return float64(cost(1000)), float64(cost(8000))
	})
}
