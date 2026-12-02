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

func TestFindUnclosedTagsLinearOnUnmatchedClosesAndMissingGT(t *testing.T) {
	const count = 2000

	src := strings.Repeat("<div>", count) + strings.Repeat("</span>", count) + strings.Repeat("<a ", count)

	start := time.Now()
	unclosed := FindUnclosedTags(src, 0, 0, len(src))
	elapsed := time.Since(start)

	if len(unclosed) != count*2 {
		t.Fatalf("expected %d unclosed tags, got %d", count*2, len(unclosed))
	}

	if elapsed > 1*time.Second {
		t.Fatalf("FindUnclosedTags took %v; expected O(N)", elapsed)
	}
}
