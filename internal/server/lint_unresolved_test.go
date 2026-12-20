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

// TestTheEditorTypesAnArgumentFromItsCallers: once the workspace is indexed,
// the editor's rule UNRESOLVED types an untyped argument from what its callers
// pass, as `clif unresolved` does by default, a caller in a .cfm page
// included: without it every call on such an argument read "has no component
// ref". A caller saved with another component changes the answer.
func TestTheEditorTypesAnArgumentFromItsCallers(t *testing.T) {
	dir := t.TempDir()
	worker := filepath.Join(dir, "Worker.cfc")
	page := filepath.Join(dir, "page.cfm")
	src := []byte("component {\n\tfunction work(svc) {\n\t\targuments.svc.run();\n\t\targuments.svc.missing();\n\t}\n}\n")

	for name, content := range map[string]string{
		"Service.cfc": `component { function run() {} }`,
		"Other.cfc":   `component { function run() {} function missing() {} }`,
		"Worker.cfc":  string(src),
		"page.cfm":    "<cfset w = new Worker()>\n<cfset w.work(new Service())>\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	s := newTestServer()
	s.WorkspaceFolders = []string{dir}
	s.configureSession(nil)
	s.indexWorkspace()

	check := s.unresolvedChecker()

	got := check(worker, src)
	if len(got) != 1 || got[0].Message != "arguments.svc.missing (method 'missing' not found in Service)" {
		t.Fatalf("with the caller passing a Service: got %+v, want only missing, not found in Service", got)
	}

	if err := os.WriteFile(page, []byte("<cfset w = new Worker()>\n<cfset w.work(new Other())>\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	s.invalidateSourceFile(page)

	if got := check(worker, src); len(got) != 0 {
		t.Errorf("after the caller was saved passing an Other: got %+v, want nothing", got)
	}
}

// TestAKeptResolverFollowsItsCallers: a save the resolver survives (its paths
// dropped, not the resolver: invalidateSourceFile's usual branch) leaves no
// argument typed by what a caller used to pass, and a file created since the
// index was built is searched as a caller.
func TestAKeptResolverFollowsItsCallers(t *testing.T) {
	dir := t.TempDir()
	worker := filepath.Join(dir, "Worker.cfc")
	src := []byte("component {\n\tfunction work(svc) {\n\t\targuments.svc.run();\n\t\targuments.svc.missing();\n\t}\n}\n")
	write := func(name, content string) string {
		t.Helper()

		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		return path
	}

	write("Service.cfc", `component { function run() {} }`)
	write("Other.cfc", `component { function run() {} function missing() {} }`)
	write("Worker.cfc", string(src))
	page := write("page.cfm", "<cfset w = new Worker()>\n<cfset w.work(new Service())>\n")

	s := newTestServer()
	s.WorkspaceFolders = []string{dir}
	s.configureSession(nil)
	s.indexWorkspace()

	check := s.unresolvedChecker()
	if got := check(worker, src); len(got) != 1 {
		t.Fatalf("with the caller passing a Service: got %+v, want missing alone", got)
	}

	// The page no longer calls work; a new one does, with an Other.
	write("page.cfm", "<cfset w = new Worker()>\n")
	created := write("page2.cfm", "<cfset w = new Worker()>\n<cfset w.work(new Other())>\n")

	s.getResolver().InvalidatePaths()
	s.callerFileChanged(page)
	s.callerFileChanged(created)

	if got := check(worker, src); len(got) != 0 {
		t.Errorf("after the callers changed: got %+v, want nothing", got)
	}
}
