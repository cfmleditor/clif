package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestUnresolvedCheckerWaitsForTheWorkspaceIndex: the editor's lint rule
// UNRESOLVED resolves against the session's resolver, so it reports nothing
// until indexWorkspace has filled the index (every call into a component not
// yet indexed would read as unresolved), then the calls that do not resolve.
func TestUnresolvedCheckerWaitsForTheWorkspaceIndex(t *testing.T) {
	dir := t.TempDir()
	page := filepath.Join(dir, "Caller.cfc")
	src := []byte(`component {
	function go() {
		var svc = new Service();
		svc.run();
		svc.missing();
	}
}
`)

	if err := os.WriteFile(filepath.Join(dir, "Service.cfc"), []byte(`component { function run() {} }`), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(page, src, 0o600); err != nil {
		t.Fatal(err)
	}

	s := newTestServer()
	s.WorkspaceFolders = []string{dir}
	s.configureSession(nil)

	check := s.unresolvedChecker()
	if got := check(page, src); len(got) != 0 {
		t.Errorf("before indexing: got %v, want nothing", got)
	}

	s.indexWorkspace()

	got := check(page, src)
	if len(got) != 1 || !strings.HasPrefix(got[0].Message, "svc.missing (") || got[0].Line != 5 {
		t.Errorf("after indexing: got %+v, want svc.missing on line 5", got)
	}
}

// TestExportLintInfersUntypedArgumentsFromCallers: clif.exportLint (cflintReports)
// must enable caller-argument inference for the UNRESOLVED rule just like
// `clif lint --write` and `clif.exportUnresolved`, so untyped `type="any"`
// parameters whose callers pass a typed component are not reported as unresolved.
func TestExportLintInfersUntypedArgumentsFromCallers(t *testing.T) {
	dir := t.TempDir()
	tablePath := filepath.Join(dir, "PdfTable.cfc")
	helperPath := filepath.Join(dir, "PlanPdf.cfc")
	reportPath := filepath.Join(dir, ".clif-lint.txt")

	tableSrc := "component {\n\tfunction addTableRow() {}\n}\n"
	helperSrc := `component {
	function render() {
		var tbl = new PdfTable();
		addRows(table=tbl);
	}
	private function addRows(any table) {
		arguments.table.addTableRow();
	}
}
`

	if err := os.WriteFile(tablePath, []byte(tableSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(helperPath, []byte(helperSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	s := newTestServer()
	s.WorkspaceFolders = []string{dir}
	s.LintEngine = "native"
	s.LintIncludes = []string{"UNRESOLVED"}
	s.configureSession(nil)

	reports, _, err := s.cflintReports(context.Background(), []string{tablePath, helperPath}, []string{reportPath})
	if err != nil {
		t.Fatalf("cflintReports error: %v", err)
	}

	if len(reports) != 1 || reports[0].entries != 0 {
		t.Fatalf("expected 0 UNRESOLVED entries when caller passes typed PdfTable, got %+v", reports)
	}
}

// TestExportLintSeesCFMIncluderVariables: IMPLICIT_SCOPE must see variables set
// by a `.cfm` template that `<cfinclude>`s a partial, both during workspace
// indexing and during `clif.exportLint`.
func TestExportLintSeesCFMIncluderVariables(t *testing.T) {
	dir := t.TempDir()
	parentPath := filepath.Join(dir, "parent.cfm")
	partialPath := filepath.Join(dir, "partial.cfm")
	reportPath := filepath.Join(dir, ".clif-lint.txt")

	parentSrc := "<cfset canCheckHMRC = false />\n<cfset hmrcAttempts = ArrayNew(1) />\n<cfinclude template=\"partial.cfm\">\n"
	partialSrc := "<cfoutput><cfif canCheckHMRC>#ArrayLen(hmrcAttempts)#</cfif></cfoutput>\n"

	if err := os.WriteFile(parentPath, []byte(parentSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(partialPath, []byte(partialSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	s := newTestServer()
	s.WorkspaceFolders = []string{dir}
	s.LintEngine = "native"
	s.LintIncludes = []string{"IMPLICIT_SCOPE"}
	s.configureSession(nil)
	s.indexWorkspace()

	reports, _, err := s.cflintReports(context.Background(), []string{parentPath, partialPath}, []string{reportPath})
	if err != nil {
		t.Fatalf("cflintReports error: %v", err)
	}

	if len(reports) != 1 || reports[0].entries != 0 {
		t.Fatalf("expected 0 IMPLICIT_SCOPE entries for variables set by .cfm includer, got %+v", reports)
	}
}
