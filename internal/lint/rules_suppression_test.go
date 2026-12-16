package lint

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnusedSuppression_OptInAndSemantics(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "sample.cfm")
	src := strings.Join([]string{
		"<!--- @CFLintIgnore AVOID_USING_CFDUMP_TAG --->",
		"<cfset x = 1>",
		"<!--- @CFLintIgnore AVOID_USING_CFDUMP_TAG --->",
		`<cfdump var="#x#">`,
		"<!--- @CFLintIgnore SOME_DISABLED_RULE --->",
		"<cfset y = 2>",
		"<cfscript>",
		"a = 1; // cflint ignore:AVOID_USING_WRITEDUMP",
		"</cfscript>",
		"",
	}, "\n")

	if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	// Default config (not opted in): UNUSED_SUPPRESSION must not fire.
	rcDefault := filepath.Join(dir, ".cflintrc")
	if err := os.WriteFile(rcDefault, []byte(`{"inheritParent":false,"includes":[{"code":"AVOID_USING_CFDUMP_TAG"},{"code":"AVOID_USING_WRITEDUMP"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	run, err := NewNativeRunner(DefaultRegistry, "", "test").Lint(context.Background(), []string{file})
	if err != nil {
		t.Fatal(err)
	}

	if len(run.Issues) != 0 {
		t.Fatalf("expected 0 issues without opt-in, got %+v", run.Issues)
	}

	// Opt in to UNUSED_SUPPRESSION: lines 1 and 8 are unused, line 3 is used,
	// line 5 targets a disabled rule and must not be flagged.
	if err := os.WriteFile(rcDefault, []byte(`{"inheritParent":false,"includes":[{"code":"AVOID_USING_CFDUMP_TAG"},{"code":"AVOID_USING_WRITEDUMP"},{"code":"UNUSED_SUPPRESSION"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	run, err = NewNativeRunner(DefaultRegistry, "", "test").Lint(context.Background(), []string{file})
	if err != nil {
		t.Fatal(err)
	}

	if len(run.Issues) != 2 {
		t.Fatalf("got %d issues, want 2: %+v", len(run.Issues), run.Issues)
	}

	if run.Issues[0].ID != "UNUSED_SUPPRESSION" || run.Issues[0].Locations[0].Line != 1 {
		t.Errorf("issue 0 = %+v, want UNUSED_SUPPRESSION on line 1", run.Issues[0].Issue)
	}

	if run.Issues[1].ID != "UNUSED_SUPPRESSION" || run.Issues[1].Locations[0].Line != 8 {
		t.Errorf("issue 1 = %+v, want UNUSED_SUPPRESSION on line 8", run.Issues[1].Issue)
	}
}

func TestMisplacedSuppression_CFQueryAndCFOutput(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "queries.cfm")
	src := strings.Join([]string{
		"<!--- @CFLintIgnore CFQUERYPARAM_REQ --->",
		`<cfquery name="q1">`,
		"SELECT * FROM users WHERE id = #url.id#",
		"</cfquery>",
		`<cfquery name="q2">`,
		"<!--- @CFLintIgnore CFQUERYPARAM_REQ --->",
		"SELECT * FROM users WHERE id = #url.id#",
		"</cfquery>",
		"<!--- @CFLintIgnore AVOID_USING_CFDUMP_TAG --->",
		"<cfoutput>",
		`<cfdump var="#a#">`,
		`<cfdump var="#b#">`,
		"</cfoutput>",
		"<!--- @CFLintIgnore AVOID_USING_CFDUMP_TAG --->",
		"<cfoutput>",
		`<cfdump var="#c#">`,
		"</cfoutput>",
		"",
	}, "\n")

	if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	rcPath := filepath.Join(dir, ".cflintrc")
	if err := os.WriteFile(rcPath, []byte(`{"inheritParent":false,"includes":[{"code":"CFQUERYPARAM_REQ"},{"code":"AVOID_USING_CFDUMP_TAG"},{"code":"MISPLACED_SUPPRESSION"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	run, err := NewNativeRunner(DefaultRegistry, "", "test").Lint(context.Background(), []string{file})
	if err != nil {
		t.Fatal(err)
	}

	if len(run.Issues) != 2 {
		t.Fatalf("got %d issues, want 2: %+v", len(run.Issues), run.Issues)
	}

	if run.Issues[0].ID != "MISPLACED_SUPPRESSION" || run.Issues[0].Locations[0].Line != 1 || !strings.Contains(run.Issues[0].Message, "<cfquery>") {
		t.Errorf("issue 0 = %+v, want MISPLACED_SUPPRESSION for <cfquery> on line 1", run.Issues[0].Issue)
	}

	if run.Issues[1].ID != "MISPLACED_SUPPRESSION" || run.Issues[1].Locations[0].Line != 9 || !strings.Contains(run.Issues[1].Message, "<cfoutput>") {
		t.Errorf("issue 1 = %+v, want MISPLACED_SUPPRESSION for <cfoutput> on line 9", run.Issues[1].Issue)
	}
}
