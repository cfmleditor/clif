package lint

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/lint/report"
	"go.lsp.dev/protocol"
)

func TestLoadRCInheritanceAndParameters(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	leaf := filepath.Join(sub, "leaf")

	if err := os.MkdirAll(leaf, 0o755); err != nil {
		t.Fatal(err)
	}

	// Root config enables MISSING_VAR and OUTPUT_ATTR and sets a parameter.
	rootRC := `{
		"includes": [{"code": "MISSING_VAR", "severity": "ERROR"}, {"code": "OUTPUT_ATTR"}],
		"parameters": {"QueryParamChecker.allowVariableExpression": "prefix"}
	}`
	// Sub config excludes OUTPUT_ATTR and overrides parameter; inherits from root.
	subRC := `{
		"excludes": [{"code": "OUTPUT_ATTR"}],
		"parameters": {"QueryParamChecker.allowVariableExpression": "override", "QueryParamChecker.allowLineExpression": "<cfloop[^>]*#${variable}#[^>]*>"}
	}`
	// Leaf config stops inheritance.
	leafRC := `{
		"inheritParent": false,
		"includes": [{"code": "AVOID_USING_CFDUMP_TAG"}],
		"excludeFiles": ["vendor/.*\\.cfc$"]
	}`

	for p, body := range map[string]string{
		filepath.Join(root, ".cflintrc"): rootRC,
		filepath.Join(sub, ".cflintrc"):  subRC,
		filepath.Join(leaf, ".cflintrc"): leafRC,
	} {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	subCfg, err := LoadRC(filepath.Join(sub, "Test.cfc"))
	if err != nil {
		t.Fatalf("LoadRC(sub): %v", err)
	}

	if !subCfg.RuleEnabled("MISSING_VAR") || subCfg.RuleEnabled("OUTPUT_ATTR") || subCfg.RuleEnabled("GLOBAL_VAR") {
		t.Errorf("sub RuleEnabled mismatch: MISSING_VAR=%v OUTPUT_ATTR=%v GLOBAL_VAR=%v",
			subCfg.RuleEnabled("MISSING_VAR"), subCfg.RuleEnabled("OUTPUT_ATTR"), subCfg.RuleEnabled("GLOBAL_VAR"))
	}

	if got := subCfg.RuleSeverity("MISSING_VAR", "WARNING"); got != "ERROR" {
		t.Errorf("sub severity override = %q, want ERROR", got)
	}

	if got := subCfg.ParamString("QueryParamChecker.allowVariableExpression"); got != "override" {
		t.Errorf("param override = %q, want override", got)
	}

	leafCfg, err := LoadRC(filepath.Join(leaf, "Test.cfc"))
	if err != nil {
		t.Fatalf("LoadRC(leaf): %v", err)
	}

	if leafCfg.RuleEnabled("MISSING_VAR") || !leafCfg.RuleEnabled("AVOID_USING_CFDUMP_TAG") {
		t.Errorf("leaf inheritParent=false failed: MISSING_VAR=%v CFDUMP=%v",
			leafCfg.RuleEnabled("MISSING_VAR"), leafCfg.RuleEnabled("AVOID_USING_CFDUMP_TAG"))
	}

	if !leafCfg.FileExcluded(filepath.Join(leaf, "vendor", "Lib.cfc")) || leafCfg.FileExcluded(filepath.Join(leaf, "App.cfc")) {
		t.Error("leaf FileExcluded mismatch")
	}
}

func TestParseSuppressions(t *testing.T) {
	src := strings.Join([]string{
		"component {",
		"\t<!--- @CFLintIgnore MISSING_VAR,OUTPUT_ATTR --->",
		"\tx = 1;",
		"\ty = 2; // cflint ignore:GLOBAL_VAR,AVOID_USING_EVALUATE",
		"\t<!--- @CFLintIgnore A, B --->",
		"\tz = 3;",
		"}",
	}, "\n")

	sup := ParseSuppressions(src)

	if !sup.IsSuppressed(3, "MISSING_VAR") || !sup.IsSuppressed(3, "output_attr") {
		t.Error("expected @CFLintIgnore on line 2 to suppress MISSING_VAR and OUTPUT_ATTR on line 3")
	}

	if sup.IsSuppressed(3, "GLOBAL_VAR") {
		t.Error("GLOBAL_VAR should not be suppressed on line 3")
	}

	if !sup.IsSuppressed(4, "GLOBAL_VAR") || !sup.IsSuppressed(4, "AVOID_USING_EVALUATE") {
		t.Error("expected inline // cflint ignore on line 4 to suppress GLOBAL_VAR and AVOID_USING_EVALUATE")
	}

	// Space ends code list, matching CFLint's parser: `@CFLintIgnore A, B` suppresses A only.
	if !sup.IsSuppressed(6, "A") || sup.IsSuppressed(6, "B") {
		t.Errorf("space-delimited list: A=%v B=%v, want true/false", sup.IsSuppressed(6, "A"), sup.IsSuppressed(6, "B"))
	}
}

func TestNativeRunnerHonorsRCAndSuppressionsAndSeverity(t *testing.T) {
	dir := t.TempDir()
	rcBody := `{"inheritParent": false, "includes": [{"code": "TEST_WARN"}, {"code": "TEST_INFO"}]}`

	if err := os.WriteFile(filepath.Join(dir, ".cflintrc"), []byte(rcBody), 0o600); err != nil {
		t.Fatal(err)
	}

	file := filepath.Join(dir, "Sample.cfc")
	src := "component {\n\t// cflint ignore:TEST_WARN\n\tx = 1;\n\ty = 2; // cflint ignore:TEST_WARN\n\tz = 3;\n}\n"

	if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	reg := NewRegistry()
	reg.Register(Rule{
		Code:            "TEST_WARN",
		DefaultSeverity: "WARNING",
		Check: func(_ *FileContext) []report.Issue {
			return []report.Issue{
				{Message: "suppressed", Locations: []report.Location{{Line: 4, Column: 2, Message: "suppressed"}}},
				{Message: "kept", Locations: []report.Location{{Line: 5, Column: 2, Message: "kept"}}},
			}
		},
	})
	reg.Register(Rule{
		Code:            "TEST_INFO",
		DefaultSeverity: "INFO",
		Check: func(_ *FileContext) []report.Issue {
			return []report.Issue{
				{Message: "low", Locations: []report.Location{{Line: 3, Column: 2, Message: "low"}}},
			}
		},
	})

	runner := NewNativeRunner(reg, "WARNING", "test")

	run, err := runner.Lint(context.Background(), []string{file})
	if err != nil {
		t.Fatalf("Lint: %v", err)
	}

	if run.TotalFiles != 1 || run.TotalLines != 6 {
		t.Errorf("totals = %d files / %d lines, want 1 / 6", run.TotalFiles, run.TotalLines)
	}

	if len(run.Issues) != 1 || run.Issues[0].ID != "TEST_WARN" || run.Issues[0].Locations[0].Line != 5 {
		t.Fatalf("issues = %+v, want single TEST_WARN on line 5", run.Issues)
	}

	diags, err := runner.Scan(context.Background(), file)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}

	if len(diags) != 1 || diags[0].Source != protocol.NewOptional("lint") || diags[0].Code != protocol.String("TEST_WARN") {
		t.Fatalf("diags = %+v, want single lint/TEST_WARN diagnostic", diags)
	}
}

func TestSuppressionsOnManyCommentsAreLinear(t *testing.T) {
	var b strings.Builder

	const n = 2000
	for range n {
		b.WriteString("<!---\n@CFLintIgnore MISSING_VAR\n--->\nx = 1;\n")
	}

	sup := ParseSuppressions(b.String())

	// First block: lines 1-3 comment, line 4 code. Last block: line n*4.
	if !sup.IsSuppressed(4, "MISSING_VAR") || !sup.IsSuppressed(n*4, "MISSING_VAR") {
		t.Fatalf("expected first (line 4) and last (line %d) lines to be suppressed", n*4)
	}
}

// A run lints its files at once and reports them in the order given.
func TestFindingsKeepTheFilesOrder(t *testing.T) {
	t.Parallel()

	sources := []report.Source{
		{Path: "/tmp/a.cfm", Content: []byte(`<cfdump var="#x#">`)},
		{Path: "/tmp/b.cfm", Content: []byte(`<cfdump var="#y#">`)},
		{Path: "/tmp/c.cfm", Content: []byte(`<cfdump var="#z#">`)},
	}

	runner := NewNativeRunner(DefaultRegistry, "INFO", "test")

	run, err := runner.LintContent(t.Context(), sources)
	if err != nil {
		t.Fatalf("LintContent: %v", err)
	}

	var got []string

	for _, iss := range run.Issues {
		if iss.ID == "AVOID_USING_CFDUMP_TAG" && len(iss.Locations) > 0 {
			got = append(got, iss.Locations[0].File)
		}
	}

	want := []string{"/tmp/a.cfm", "/tmp/b.cfm", "/tmp/c.cfm"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("order = %v, want %v", got, want)
	}
}
