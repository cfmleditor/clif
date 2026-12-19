//go:build ignore

// go test scripts/lint_report.go scripts/lint_report_test.go

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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

// fakeClif stands in for a build: a shell script with body.
func fakeClif(t *testing.T, body string) string {
	t.Helper()

	bin := filepath.Join(t.TempDir(), "clif")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	return bin
}

// A code base's own severity floor must not filter what is compared.
func TestRunIgnoresTheConfigsSeverityFloor(t *testing.T) {
	args := filepath.Join(t.TempDir(), "args")

	if _, _, err := run(fakeClif(t, `echo "$@" > `+args+`; echo '{"issues":[]}'`), t.TempDir(), []string{"A"}); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(args)
	if err != nil || !strings.Contains(string(got), "--strict") {
		t.Errorf("ran with %q, %v", got, err)
	}
}

func TestNoSharedRuleIsAnError(t *testing.T) {
	bin := fakeClif(t, `case "$*" in *"--rules NEW"*) echo "--rules NEW: no such native rule" >&2; exit 2;; esac; echo '{"issues":[]}'`)

	if rules, err := shared([]string{bin}, []string{"NEW"}); err == nil {
		t.Errorf("rules %q left, and no error", rules)
	}
}
