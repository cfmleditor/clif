package config

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

// TestResolveCheckDefaults: a config without the block runs CFLint alone and
// fails on any finding, using the reports the config generates as baselines.
func TestResolveCheckDefaults(t *testing.T) {
	dir := t.TempDir()

	for name, cfg := range map[string]*JSON{
		"no block":    {},
		"empty block": {Check: &Check{}},
	} {
		got := Resolve(cfg, dir).Check

		want := ResolvedCheck{Checks: DefaultChecks()}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: Resolve().Check = %+v, want %+v", name, got, want)
		}
	}

	if !slices.Equal(DefaultChecks(), []string{CheckLint}) {
		t.Errorf("DefaultChecks() = %v, want [lint]", DefaultChecks())
	}
}

// TestResolveCheckReadsEveryKey: each key the JSON names reaches the resolved
// block, a baseline made absolute against the config's directory.
func TestResolveCheckReadsEveryKey(t *testing.T) {
	dir := t.TempDir()

	var cfg JSON

	src := []byte(`{"check": {
		"checks": [" Format", "unresolved", "format", ""],
		"cflint": {"minSeverity": "WARNING", "maxFindings": 3, "baseline": "none"},
		"unresolved": {"baseline": "reports/unresolved.txt", "maxFindings": 0},
		"scan": {"maxFindings": 1},
		"format": {"maxFindings": 2}
	}}`)
	if err := json.Unmarshal(src, &cfg); err != nil {
		t.Fatal(err)
	}

	got := Resolve(&cfg, dir).Check
	want := ResolvedCheck{
		Checks:     []string{CheckFormat, CheckUnresolved},
		Lint:       ResolvedCheckRule{MinSeverity: "WARNING", MaxFindings: 3, Baseline: BaselineNone},
		Unresolved: ResolvedCheckRule{Baseline: filepath.Join(dir, "reports", "unresolved.txt")},
		Scan:       ResolvedCheckRule{MaxFindings: 1},
		Format:     ResolvedCheckRule{MaxFindings: 2},
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("Resolve().Check =\n%+v\nwant\n%+v", got, want)
	}

	for _, name := range KnownChecks() {
		if got.Rule(name) == (ResolvedCheckRule{}) {
			t.Errorf("Rule(%q) is the zero rule; Rule does not reach that check", name)
		}
	}
}

// TestCheckRuleFieldsMerge: a child naming one key keeps its parent's others,
// in every rule and for every key, and a stated zero overrides an allowance.
func TestCheckRuleFieldsMerge(t *testing.T) {
	three, zero := 3, 0
	base := &JSON{Check: &Check{
		Checks: []string{CheckScan},
		CFLint: &CheckRule{MinSeverity: "ERROR", MaxFindings: &three, Baseline: "a.txt"},
		Format: &CheckRule{MaxFindings: &three},
	}}
	over := &JSON{Check: &Check{
		Lint: &CheckRule{MaxFindings: &zero},
		Scan: &CheckRule{MaxFindings: &three},
	}}

	got := Merge(base, over).Check

	if !slices.Equal(got.Checks, []string{CheckScan}) {
		t.Errorf("checks = %v, want the parent's", got.Checks)
	}

	if got.Lint.MinSeverity != "ERROR" || got.Lint.Baseline != "a.txt" || *got.Lint.MaxFindings != 0 {
		t.Errorf("lint = %+v, want the parent's severity and baseline with the child's zero", got.Lint)
	}

	if got.Format == nil || *got.Format.MaxFindings != 3 || got.Scan == nil || *got.Scan.MaxFindings != 3 {
		t.Errorf("format %+v / scan %+v: a rule only one side names was dropped", got.Format, got.Scan)
	}

	if got := Merge(base, &JSON{Check: &Check{Checks: []string{CheckFormat}}}).Check.Checks; !slices.Equal(got, []string{CheckFormat}) {
		t.Errorf("a child's checks list = %v, want it to replace the parent's", got)
	}

	// Every CheckRule field is merged: set each on over alone and see it win.
	rt := reflect.TypeFor[CheckRule]()
	for i := range rt.NumField() {
		rule := &CheckRule{}
		fv := reflect.ValueOf(rule).Elem().Field(i)

		switch fv.Kind() {
		case reflect.String:
			fv.SetString("x")
		case reflect.Pointer:
			fv.Set(reflect.ValueOf(&three))
		default:
			t.Fatalf("CheckRule.%s: a %s field this test does not set", rt.Field(i).Name, fv.Kind())
		}

		merged := mergeCheckRule(&CheckRule{}, rule)
		if !reflect.DeepEqual(merged, rule) {
			t.Errorf("mergeCheckRule drops CheckRule.%s", rt.Field(i).Name)
		}
	}
}

func TestUnknownChecks(t *testing.T) {
	if got := UnknownChecks([]string{"lint", "bogus", "format"}); !slices.Equal(got, []string{"bogus"}) {
		t.Errorf("UnknownChecks = %v, want [bogus]", got)
	}
}

// TestTheLintChecksOldNameStillWorks: the check was called cflint, and a config
// or a command line that says so means lint, whichever name a parent used.
func TestTheLintChecksOldNameStillWorks(t *testing.T) {
	parse := func(src string) *Check {
		t.Helper()

		var c Check
		if err := json.Unmarshal([]byte(src), &c); err != nil {
			t.Fatal(err)
		}

		return &c
	}

	oldKey := parse(`{"checks": ["CFLint", "lint", "scan"], "cflint": {"maxFindings": 5}}`)
	newKey := parse(`{"lint": {"maxFindings": 2, "minSeverity": "ERROR"}}`)

	r := ResolveCheck(oldKey, "/w")
	if want := []string{CheckLint, CheckScan}; !slices.Equal(r.Checks, want) || r.Lint.MaxFindings != 5 {
		t.Errorf("checks %v allowing %d, want %v allowing 5", r.Checks, r.Lint.MaxFindings, want)
	}

	r = ResolveCheck(mergeCheck(newKey, oldKey), "/w")
	if r.Lint.MaxFindings != 5 || r.Lint.MinSeverity != "ERROR" {
		t.Errorf("a child's cflint over a parent's lint = %+v, want 5 allowed at ERROR", r.Lint)
	}

	if r = ResolveCheck(mergeCheck(oldKey, newKey), "/w"); r.Lint.MaxFindings != 2 {
		t.Errorf("a child's lint over a parent's cflint allows %d, want 2", r.Lint.MaxFindings)
	}
}
