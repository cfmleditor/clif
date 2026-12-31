package parser

import (
	"strings"
	"testing"
	"time"
)

func TestTagProblemsLinearOnUnmatchedCloses(t *testing.T) {
	const count = 2000

	src := strings.Repeat("<cfif a>", count) + strings.Repeat("</cfloop>", count)

	start := time.Now()
	probs := TagProblems(src)
	elapsed := time.Since(start)

	if len(probs) != count*2 {
		t.Fatalf("expected %d problems, got %d", count*2, len(probs))
	}

	if elapsed > 1*time.Second {
		t.Fatalf("TagProblems took %v on %d unclosed + unmatched tags; expected O(N)", elapsed, count)
	}
}
