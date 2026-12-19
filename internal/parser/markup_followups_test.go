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

// Reading a long unquoted value takes time in its length, not its square.
func TestFollowup_LongUnquotedValueIsLinear(t *testing.T) {
	tag := "<cfset data=[" + strings.Repeat(`{"a":"1","b":"2"},`, 8000) + "1]>"
	start := time.Now()

	if got := ReadMarkupTag(tag, len("<cfset"), nil); got != len(tag)-1 {
		t.Errorf("ends at %d, want %d", got, len(tag)-1)
	}

	if took := time.Since(start); took > 500*time.Millisecond {
		t.Errorf("took %v for %d KB", took, len(tag)/1024)
	}
}
