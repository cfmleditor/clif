package parser

import (
	"math"
	"strings"
	"testing"
	"time"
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
	cost := func(entries int) time.Duration {
		tag := "<cfset data=[" + strings.Repeat(`{"a":"1","b":"2"},`, entries) + "1]>"
		best := time.Duration(math.MaxInt64)

		for range 5 {
			start := time.Now()

			if got := ReadMarkupTag(tag, len("<cfset"), nil); got != len(tag)-1 {
				t.Fatalf("ends at %d, want %d", got, len(tag)-1)
			}

			best = min(best, time.Since(start))
		}

		return best
	}

	small, large := cost(1000), cost(8000)
	if large > 3*8*max(small, time.Microsecond) {
		t.Errorf("%v for 1000 entries, %v for 8000", small, large)
	}
}
