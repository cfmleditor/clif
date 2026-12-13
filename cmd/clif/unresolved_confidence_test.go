package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/unresolved"
)

func TestConfidenceFlags(t *testing.T) {
	for _, flag := range []string{"--write", "--known-issues", "--global-defs", "--speculative", "--speculative-native", "--speculative-ranked", "--speculative-methods", "--assume-open-world"} {
		fl, _ := parseUnresolvedFlags([]string{"--confidence", flag, "src"})
		if !fl.confidence || fl.confidenceCompatible() {
			t.Fatal(flag)
		}
	}

	fl, paths := parseUnresolvedFlags([]string{"--confidence", "--json", "src"})
	if !fl.confidenceCompatible() || !unresolvedOptions(nil, paths, &fl).Confidence {
		t.Fatal(fl)
	}

	fl, _ = parseUnresolvedFlags([]string{"--confidence", "--no-confidence", "src"})
	if fl.confidence {
		t.Fatal("could not restore strict output")
	}
}

func TestConfidenceOutput(t *testing.T) {
	rep := unresolved.Report{Resolved: 5, Calls: []unresolved.Call{
		{File: "p.cfc", Function: "one", Reason: "missing"},
		{File: "p.cfc", Function: "two", Reason: "unknown", Inference: &unresolved.Inference{Level: "high", Policy: "receiver-methods", Target: "Example.cfc", Ownership: "unproven"}},
	}}

	var out, summary bytes.Buffer
	if err := writeConfidence(&out, &summary, &rep, true); err != nil {
		t.Fatal(err)
	}

	var audit struct {
		Calls          []unresolved.Call `json:"calls"`
		InferredCalls  []unresolved.Call `json:"inferredCalls"`
		Resolved       int               `json:"resolved"`
		Unresolved     int               `json:"unresolved"`
		ByLevel        map[string]int    `json:"inferredByLevel"`
		Inferred       int               `json:"inferred"`
		StrictFindings int               `json:"strictFindings"`
	}
	if err := json.Unmarshal(out.Bytes(), &audit); err != nil {
		t.Fatal(err)
	}

	if audit.ByLevel["high"] != 1 || audit.Resolved != 5 || audit.StrictFindings != 2 || audit.Unresolved != 1 || audit.Inferred != 1 || len(audit.Calls) != 1 || len(audit.InferredCalls) != 1 || audit.InferredCalls[0].Reason != "unknown" || audit.Calls[0].Function != "one" || len(rep.Calls) != 2 {
		t.Fatal(out.String())
	}

	out.Reset()

	if err := writeConfidence(&out, &summary, &rep, false); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(out.String(), "high confidence") || !strings.Contains(out.String(), "[inferred]") || !strings.Contains(out.String(), "[unresolved]") || !strings.Contains(out.String(), "Example.cfc") {
		t.Fatal(out.String())
	}

	out.Reset()

	if err := writeConfidence(&out, &summary, &unresolved.Report{}, true); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(out.String(), `"inferredCalls": []`) {
		t.Fatal(out.String())
	}
}

func TestConfidenceShowsEveryAmbiguousLocation(t *testing.T) {
	e := &unresolved.MethodEvidence{Function: "shared", PossibleTargets: []unresolved.SourceTarget{{File: "A.cfc"}, {File: "B.cfc", Line: 8, Column: 3, Generated: true}}}
	rep := &unresolved.Report{Calls: []unresolved.Call{{Function: "shared", MethodEvidence: e}}}

	var out, summary bytes.Buffer
	if err := writeConfidence(&out, &summary, rep, false); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"[unresolved]", "2 possible targets for shared (ownership unproven)", "A.cfc:1:1", "B.cfc:9:4 (generated accessor)"} {
		if !strings.Contains(out.String(), want) {
			t.Fatal(out.String())
		}
	}
}

func TestConfidenceShowsUncertainParents(t *testing.T) {
	rep := &unresolved.Report{Calls: []unresolved.Call{{Function: "tests.Base", Unchecked: 2, Candidates: []unresolved.Candidate{
		{File: "suite/Base.cfc", Basis: []string{"1 of 2 unchecked calls match visible methods", "Unmatched methods: typo"}},
		{File: "other/Base.cfc", Basis: []string{"Runtime mapping unverified"}},
	}}}}

	var out, summary bytes.Buffer
	if err := writeConfidence(&out, &summary, rep, false); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"[unresolved]", "suite/Base.cfc", "Unmatched methods: typo", "other/Base.cfc", "Runtime mapping unverified"} {
		if !strings.Contains(out.String(), want) {
			t.Fatal(out.String())
		}
	}
}
