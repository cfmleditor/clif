package report

import (
	"encoding/json"
	"strings"
	"testing"
)

type sonarReport struct {
	Rules []struct {
		ID                 string `json:"id"`
		Name               string `json:"name"`
		Description        string `json:"description"`
		EngineID           string `json:"engineId"`
		CleanCodeAttribute string `json:"cleanCodeAttribute"`
		Impacts            []struct {
			SoftwareQuality string `json:"softwareQuality"`
			Severity        string `json:"severity"`
		} `json:"impacts"`
	} `json:"rules"`
	Issues []struct {
		RuleID          string `json:"ruleId"`
		PrimaryLocation struct {
			Message   string `json:"message"`
			FilePath  string `json:"filePath"`
			TextRange *struct {
				StartLine int `json:"startLine"`
			} `json:"textRange"`
		} `json:"primaryLocation"`
	} `json:"issues"`
}

// The generic external issue format: one rule per code, saying what it
// affects, and one issue per location with a path relative to the root.
func TestSonarFormat(t *testing.T) {
	run := &Run{Issues: []RunIssue{
		{ID: "CFQUERYPARAM_REQ", Severity: "WARNING", Locations: []Location{
			{File: "/proj/a/repo.cfc", Line: 3, Message: "<cfquery> should use <cfqueryparam> for variable 'h(a=\"x\",\n  b=1)'."},
		}},
		{ID: "CFQUERYPARAM_REQ", Severity: "ERROR", Locations: []Location{{File: "/proj/b.cfc", Line: 9, Message: "m"}}},
		{ID: "VAR_INVALID_NAME", Severity: "INFO", Locations: []Location{{File: "/elsewhere/c.cfc", Line: 1, Message: "n"}}},
		{ID: "PARSE_ERROR", Severity: "ERROR", Locations: []Location{{File: "/proj/d.cfc", Message: "p"}}},
	}}

	var b strings.Builder
	if err := WriteSonar(&b, run, "/proj"); err != nil {
		t.Fatal(err)
	}

	var r sonarReport
	if err := json.Unmarshal([]byte(b.String()), &r); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, b.String())
	}

	type want struct{ quality, severity, attr string }

	wantRules := map[string]want{
		"CFQUERYPARAM_REQ": {"SECURITY", "HIGH", "TRUSTWORTHY"}, // the highest of its findings
		"VAR_INVALID_NAME": {"MAINTAINABILITY", "LOW", "IDENTIFIABLE"},
		"PARSE_ERROR":      {"RELIABILITY", "HIGH", "LOGICAL"},
	}

	if len(r.Rules) != len(wantRules) {
		t.Fatalf("%d rules, want %d", len(r.Rules), len(wantRules))
	}

	for _, rl := range r.Rules {
		w := wantRules[rl.ID]
		if rl.EngineID != "clif" || rl.Name == "" || rl.Description != "clif lint rule "+rl.ID+"." || len(rl.Impacts) != 1 ||
			rl.Impacts[0].SoftwareQuality != w.quality || rl.Impacts[0].Severity != w.severity || rl.CleanCodeAttribute != w.attr {
			t.Errorf("rule %s = %+v, want %+v", rl.ID, rl, w)
		}
	}

	if len(r.Issues) != 4 {
		t.Fatalf("%d issues, want 4", len(r.Issues))
	}

	first := r.Issues[0].PrimaryLocation
	if first.FilePath != "a/repo.cfc" || first.TextRange == nil || first.TextRange.StartLine != 3 || strings.Contains(first.Message, "\n") {
		t.Errorf("first issue = %+v: want a relative path, line 3, a one-line message", first)
	}

	if got := r.Issues[2].PrimaryLocation.FilePath; got != "/elsewhere/c.cfc" {
		t.Errorf("a file outside the root kept path %q, want it absolute", got)
	}

	if r.Issues[3].PrimaryLocation.TextRange != nil {
		t.Error("an issue with no line should carry no textRange (the whole file)")
	}
}

// A stray control character stops the file parsing, so its rule is filed as
// reliability, as PARSE_ERROR is, not left to default to maintainability.
func TestInvalidSourceCharacterIsReliability(t *testing.T) {
	if got := sonarQuality["INVALID_SOURCE_CHARACTER"]; got != "RELIABILITY" {
		t.Errorf("INVALID_SOURCE_CHARACTER quality = %q, want RELIABILITY", got)
	}
}
