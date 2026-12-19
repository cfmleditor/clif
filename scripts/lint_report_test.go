//go:build ignore

// go test scripts/lint_report.go scripts/lint_report_test.go

package main

import "testing"

func TestCompareSeparatesMovedFromAddedAndRemoved(t *testing.T) {
	at := func(rule string, line int) finding {
		return finding{Rule: rule, File: "a.cfm", Message: "m", Line: line}
	}

	c := compare(
		[]finding{at("SAME", 1), at("MOVED", 2), at("GONE", 3), at("TWICE", 4), at("TWICE", 4)},
		[]finding{at("SAME", 1), at("MOVED", 9), at("NEW", 3), at("TWICE", 4)},
	)

	if len(c.moved) != 1 || c.moved[0] != [2]finding{at("MOVED", 2), at("MOVED", 9)} {
		t.Errorf("moved = %v", c.moved)
	}

	if len(c.added) != 1 || c.added[0] != at("NEW", 3) {
		t.Errorf("added = %v", c.added)
	}

	if len(c.removed) != 2 || c.removed[0] != at("GONE", 3) || c.removed[1] != at("TWICE", 4) {
		t.Errorf("removed = %v", c.removed)
	}
}

func TestARuleThatVariesBetweenRunsIsNamed(t *testing.T) {
	same, flaky := finding{Rule: "SAME", Line: 1}, finding{Rule: "FLAKY", Line: 2}

	if got := unstable([][]finding{{same, flaky}, {same}}); len(got) != 1 || got[0] != "FLAKY" {
		t.Errorf("unstable = %v", got)
	}

	if got := without([]finding{same, flaky}, []string{"FLAKY"}); len(got) != 1 || got[0] != same {
		t.Errorf("without = %v", got)
	}
}
