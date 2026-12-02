package report

import (
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/knownissues"
)

func bruteForcePairNearest(issues []RunIssue, idx []int, baseline []knownissues.Entry, ents []int, known, used []bool) int {
	n := 0

	for {
		bestIssue, bestEntry, bestDist := -1, -1, 0

		for _, i := range idx {
			if known[i] {
				continue
			}

			line := FirstLocation(&issues[i].Issue).Line - 1

			for _, e := range ents {
				if used[e] {
					continue
				}

				d := baseline[e].Line - line
				if d < 0 {
					d = -d
				}

				if bestIssue < 0 || d < bestDist {
					bestIssue, bestEntry, bestDist = i, e, d
				}
			}
		}

		if bestIssue < 0 {
			return n
		}

		known[bestIssue], used[bestEntry] = true, true
		n++
	}
}

func makeRunIssueAtLine(line1Based int) RunIssue {
	var r RunIssue

	r.Locations = []Location{{Line: line1Based}}

	return r
}

func assertMatchedLineCounts(t *testing.T, label string, lines []int, got, want []bool) {
	t.Helper()

	gotCounts, wantCounts := map[int]int{}, map[int]int{}

	for i, l := range lines {
		if got[i] {
			gotCounts[l]++
		}

		if want[i] {
			wantCounts[l]++
		}
	}

	for l, c := range wantCounts {
		if gotCounts[l] != c {
			t.Fatalf("matched %s at line %d = %d, want %d", label, l, gotCounts[l], c)
		}
	}
}

func TestPairNearestMatchesBruteForce(t *testing.T) {
	cases := []struct {
		name       string
		issueLines []int // 1-based
		entryLines []int // 0-based
		preKnown   []int
		preUsed    []int
	}{
		{
			name:       "exact and shifted",
			issueLines: []int{1, 5, 10, 20},
			entryLines: []int{0, 6, 9, 30},
		},
		{
			name:       "duplicate lines uneven counts",
			issueLines: []int{10, 10, 10, 15, 25},
			entryLines: []int{9, 9, 14},
		},
		{
			name:       "interleaved with ties",
			issueLines: []int{2, 8, 12, 12, 30},
			entryLines: []int{0, 5, 11, 11, 11, 20, 40},
		},
		{
			name:       "pre-marked known and used",
			issueLines: []int{1, 3, 5, 7},
			entryLines: []int{0, 2, 4, 6},
			preKnown:   []int{1},
			preUsed:    []int{2},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			issues := make([]RunIssue, len(tc.issueLines))
			idx := make([]int, len(tc.issueLines))

			for i, l := range tc.issueLines {
				issues[i] = makeRunIssueAtLine(l)
				idx[i] = i
			}

			baseline := make([]knownissues.Entry, len(tc.entryLines))
			ents := make([]int, len(tc.entryLines))

			for i, l := range tc.entryLines {
				baseline[i] = knownissues.Entry{Line: l}
				ents[i] = i
			}

			gotKnown, gotUsed := make([]bool, len(issues)), make([]bool, len(baseline))
			wantKnown, wantUsed := make([]bool, len(issues)), make([]bool, len(baseline))

			for _, k := range tc.preKnown {
				gotKnown[k], wantKnown[k] = true, true
			}

			for _, u := range tc.preUsed {
				gotUsed[u], wantUsed[u] = true, true
			}

			got := pairNearest(issues, idx, baseline, ents, gotKnown, gotUsed)
			want := bruteForcePairNearest(issues, idx, baseline, ents, wantKnown, wantUsed)

			if got != want {
				t.Fatalf("matched = %d, want %d", got, want)
			}

			assertMatchedLineCounts(t, "issues", tc.issueLines, gotKnown, wantKnown)
			assertMatchedLineCounts(t, "entries", tc.entryLines, gotUsed, wantUsed)
		})
	}
}

func TestPairNearestScalesOnManySameKeyIssues(t *testing.T) {
	const count = 4000

	issues := make([]RunIssue, count)
	idx := make([]int, count)
	baseline := make([]knownissues.Entry, count)
	ents := make([]int, count)

	for i := range count {
		issues[i] = makeRunIssueAtLine(i*3 + 2)
		idx[i] = i
		baseline[i] = knownissues.Entry{Line: i*3 + 1}
		ents[i] = i
	}

	known := make([]bool, count)
	used := make([]bool, count)

	start := time.Now()
	matched := pairNearest(issues, idx, baseline, ents, known, used)
	elapsed := time.Since(start)

	if matched != count {
		t.Fatalf("matched = %d, want %d", matched, count)
	}

	if elapsed > 2*time.Second {
		t.Fatalf("pairNearest took %v for %d same-key items; expected O(K log K)", elapsed, count)
	}
}
