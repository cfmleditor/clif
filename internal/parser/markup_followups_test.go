package parser

import (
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
	// Each size is read until the time is long enough for any clock to
	// measure: Windows' steps are coarser than one read of the small one.
	cost := func(entries int) time.Duration {
		tag := "<cfset data=[" + strings.Repeat(`{"a":"1","b":"2"},`, entries) + "1]>"
		reads := 0

		start := time.Now()
		for time.Since(start) < 100*time.Millisecond {
			if got := ReadMarkupTag(tag, len("<cfset"), nil); got != len(tag)-1 {
				t.Fatalf("ends at %d, want %d", got, len(tag)-1)
			}

			reads++
		}

		return time.Since(start) / time.Duration(reads)
	}

	small, large := cost(1000), cost(8000)
	if large > 3*8*small {
		t.Errorf("%v for 1000 entries, %v for 8000", small, large)
	}
}
