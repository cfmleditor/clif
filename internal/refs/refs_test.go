package refs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/testutil"
	"github.com/cfmleditor/clif/internal/vfs"
	"go.lsp.dev/uri"
)

// testResolver is the workspace's resolver over dir: the one refs verifies a
// call against and parses by.
func testResolver(dir string) *resolve.Resolver {
	return resolve.NewBatchResolver(vfs.OS{}, index.New(), &resolve.Settings{WorkspaceFolders: []string{dir}})
}

// TestTrace_OnlyMatchesTargetComponent verifies that "find all calls to"
// persist.cfc::GetData only finds calls that resolve to persist.cfc,
// not calls to service.cfc::GetData or controller.cfc::GetData.
func TestTrace_OnlyMatchesTargetComponent(t *testing.T) {
	dir := testutil.Testdata("refs")
	fs := vfs.OS{}
	roots := []string{dir}

	persistPath, _ := filepath.Abs(filepath.Join(dir, "persist.cfc"))
	servicePath, _ := filepath.Abs(filepath.Join(dir, "service.cfc"))

	opts := Options{
		FuncName:   "GetData",
		SourceFile: persistPath,
		Resolver:   testResolver(dir),
	}

	entries := Trace(fs, roots, &opts)

	// Trace follows a wrapper by rewriting FuncName and SourceFile on its own
	// copy of the options. It receives a pointer, so a copy dropped in a refactor
	// would rewrite the caller's instead.
	if opts.FuncName != "GetData" || opts.SourceFile != persistPath {
		t.Errorf("Trace changed the caller's options: FuncName %q, SourceFile %q", opts.FuncName, opts.SourceFile)
	}

	// Only consider resolved entries
	controllerPath, _ := filepath.Abs(filepath.Join(dir, "controller.cfc"))
	viewPath, _ := filepath.Abs(filepath.Join(dir, "view.cfm"))

	for _, e := range entries {
		if !e.Resolved {
			continue
		}

		absFile, _ := filepath.Abs(e.File)
		if absFile == controllerPath {
			t.Errorf("should not match controller.cfc: line %d %s", e.Line, e.Call)
		}

		if absFile == viewPath {
			t.Errorf("should not match view.cfm: line %d %s", e.Line, e.Call)
		}
	}

	found := false

	for _, e := range entries {
		if !e.Resolved {
			continue
		}

		absFile, _ := filepath.Abs(e.File)
		if absFile == servicePath && e.Function == "GetData" {
			found = true
		}
	}

	if !found {
		t.Errorf("expected call in service.cfc::GetData, got %d entries", len(entries))

		for _, e := range entries {
			t.Logf("  %s:%d func=%s call=%s", e.File, e.Line, e.Function, e.Call)
		}
	}
}

// TestTrace_RecursesUpstream verifies that same-file callers are traced recursively.
// controller.cfc::GetReport calls GetData (same file), so tracing GetData should
// find GetReport, then recursively find view.cfm calling GetReport.
// It should NOT find a.cfc, b.cfc, persist.cfc, or report_view.cfm.
func TestTrace_RecursesUpstream(t *testing.T) {
	dir := testutil.Testdata("refs")
	fs := vfs.OS{}
	roots := []string{dir}

	controllerPath, _ := filepath.Abs(filepath.Join(dir, "controller.cfc"))

	opts := Options{
		FuncName:   "GetData",
		SourceFile: controllerPath,
		Resolver:   testResolver(dir),
	}

	entries := Trace(fs, roots, &opts)

	// Only consider resolved entries
	// Negative assertions — unrelated files must not appear
	excluded := map[string]string{
		"a.cfc":       filepath.Join(dir, "a.cfc"),
		"b.cfc":       filepath.Join(dir, "b.cfc"),
		"persist.cfc": filepath.Join(dir, "persist.cfc"),
	}
	for name, path := range excluded {
		absPath, _ := filepath.Abs(path)

		for _, e := range entries {
			if !e.Resolved {
				continue
			}

			absFile, _ := filepath.Abs(e.File)
			if absFile == absPath {
				t.Errorf("should not match %s: line %d func=%s call=%s", name, e.Line, e.Function, e.Call)
			}
		}
	}

	// Positive assertions
	foundGetReport := false
	foundView := false
	viewPath, _ := filepath.Abs(filepath.Join(dir, "view.cfm"))

	for _, e := range entries {
		if !e.Resolved {
			continue
		}

		absFile, _ := filepath.Abs(e.File)
		if absFile == controllerPath && e.Function == "GetReport" {
			foundGetReport = true
		}

		if absFile == viewPath {
			foundView = true
		}
	}

	if !foundGetReport {
		t.Errorf("expected same-file caller GetReport")

		for _, e := range entries {
			t.Logf("  %s:%d func=%s call=%s", e.File, e.Line, e.Function, e.Call)
		}
	}

	if !foundView {
		t.Errorf("expected view.cfm calling GetReport (recursive)")

		for _, e := range entries {
			t.Logf("  %s:%d func=%s call=%s", e.File, e.Line, e.Function, e.Call)
		}
	}
}

// TestTrace_DoesNotMatchSameNameInOtherFile verifies that an unqualified call
// to DoWork() in b.cfc does not match when tracing a.cfc::DoWork.
// Also verifies that controller.cfc, service.cfc, persist.cfc are excluded.
func TestTrace_DoesNotMatchSameNameInOtherFile(t *testing.T) {
	dir := testutil.Testdata("refs")
	fs := vfs.OS{}
	roots := []string{dir}

	aPath, _ := filepath.Abs(filepath.Join(dir, "a.cfc"))

	opts := Options{
		FuncName:   "DoWork",
		SourceFile: aPath,
		Resolver:   testResolver(dir),
	}

	entries := Trace(fs, roots, &opts)

	// Only consider resolved entries
	var resolved []Entry

	for _, e := range entries {
		if e.Resolved {
			resolved = append(resolved, e)
		}
	}

	// Negative assertions — no file other than a.cfc should appear
	for _, e := range resolved {
		absFile, _ := filepath.Abs(e.File)
		if absFile != aPath {
			t.Errorf("should not match %s: line %d func=%s call=%s", filepath.Base(e.File), e.Line, e.Function, e.Call)
		}
	}

	// Positive: should find a.cfc::Process and a.cfc::GetReport (both call DoWork)
	foundProcess := false
	foundGetReport := false

	for _, e := range resolved {
		absFile, _ := filepath.Abs(e.File)
		if absFile == aPath && e.Function == "Process" {
			foundProcess = true
		}

		if absFile == aPath && e.Function == "GetReport" {
			foundGetReport = true
		}
	}

	if !foundProcess {
		t.Errorf("expected a.cfc::Process")
	}

	if !foundGetReport {
		t.Errorf("expected a.cfc::GetReport")
	}

	if t.Failed() {
		for _, e := range entries {
			t.Logf("  %s:%d func=%s call=%s", e.File, e.Line, e.Function, e.Call)
		}
	}
}

// TestTrace_SameFileMatchToleratesPathFormatting verifies that a same-file bare
// call still matches when SourceFile (derived from a client-supplied document
// URI) differs cosmetically from the path produced by walking the workspace —
// e.g. case differences or redundant "./" segments. This mirrors how the
// findRefs LSP command previously lost same-file matches when the URI-decoded
// path didn't compare byte-for-byte equal to the filesystem-walked path.
func TestTrace_SameFileMatchToleratesPathFormatting(t *testing.T) {
	dir := testutil.Testdata("refs")
	fs := vfs.OS{}
	roots := []string{dir}

	aPath, _ := filepath.Abs(filepath.Join(dir, "a.cfc"))
	messySourceFile := filepath.Join(filepath.Dir(aPath), ".", strings.ToUpper(filepath.Base(aPath)))

	opts := Options{
		FuncName:   "DoWork",
		SourceFile: messySourceFile,
		Resolver:   testResolver(dir),
	}

	entries := Trace(fs, roots, &opts)

	foundProcess := false
	foundGetReport := false

	for _, e := range entries {
		if !e.Resolved {
			continue
		}

		absFile, _ := filepath.Abs(e.File)
		if absFile != aPath {
			continue
		}

		switch e.Function {
		case "Process":
			foundProcess = true
		case "GetReport":
			foundGetReport = true
		}
	}

	if !foundProcess {
		t.Errorf("expected a.cfc::Process to match despite cosmetic SourceFile differences")
	}

	if !foundGetReport {
		t.Errorf("expected a.cfc::GetReport to match despite cosmetic SourceFile differences")
	}
}

// TestTrace_GetReportChainIsolated verifies that tracing controller.cfc::GetReport
// finds RunReport (same-file caller) and report_view.cfm (calls RunReport),
// but does NOT find a.cfc::RunReport, b.cfc::RunReport, or other unrelated files.
func TestTrace_GetReportChainIsolated(t *testing.T) {
	dir := testutil.Testdata("refs")
	fs := vfs.OS{}
	roots := []string{dir}

	controllerPath, _ := filepath.Abs(filepath.Join(dir, "controller.cfc"))

	opts := Options{
		FuncName:   "GetReport",
		SourceFile: controllerPath,
		Resolver:   testResolver(dir),
	}

	entries := Trace(fs, roots, &opts)

	// Only consider resolved entries
	// Negative assertions — unrelated files must not appear
	excluded := []string{"a.cfc", "b.cfc", "persist.cfc", "service.cfc"}
	for _, name := range excluded {
		absPath, _ := filepath.Abs(filepath.Join(dir, name))

		for _, e := range entries {
			if !e.Resolved {
				continue
			}

			absFile, _ := filepath.Abs(e.File)
			if absFile == absPath {
				t.Errorf("should not match %s: line %d func=%s call=%s", name, e.Line, e.Function, e.Call)
			}
		}
	}

	// Positive: should find controller.cfc::RunReport (same-file caller of GetReport)
	foundRunReport := false

	for _, e := range entries {
		if !e.Resolved {
			continue
		}

		absFile, _ := filepath.Abs(e.File)
		if absFile == controllerPath && e.Function == "RunReport" {
			foundRunReport = true
		}
	}

	if !foundRunReport {
		t.Errorf("expected controller.cfc::RunReport")
	}

	// Positive: should find report_view.cfm calling RunReport (recursive)
	reportViewPath, _ := filepath.Abs(filepath.Join(dir, "report_view.cfm"))
	foundReportView := false

	for _, e := range entries {
		if !e.Resolved {
			continue
		}

		absFile, _ := filepath.Abs(e.File)
		if absFile == reportViewPath {
			foundReportView = true
		}
	}

	if !foundReportView {
		t.Errorf("expected report_view.cfm calling RunReport (recursive)")
	}

	if t.Failed() {
		for _, e := range entries {
			t.Logf("  %s:%d func=%s call=%s", e.File, e.Line, e.Function, e.Call)
		}
	}
}

// TestTrace_DepthAndViaAnnotateChain verifies that Trace stamps Depth/Via/ViaFile
// on entries reached through recursion, so a caller can tell a direct call to the
// traced target apart from a call to a same-named wrapper that itself, further
// down the chain, reaches the target — and that FormatResult renders this as
// separate "Direct" / "Indirect ... via ..." groups instead of one flat list.
func TestTrace_DepthAndViaAnnotateChain(t *testing.T) {
	dir := testutil.Testdata("refs")
	fs := vfs.OS{}
	roots := []string{dir}

	controllerPath, _ := filepath.Abs(filepath.Join(dir, "controller.cfc"))

	opts := Options{
		FuncName:   "GetReport",
		SourceFile: controllerPath,
		Resolver:   testResolver(dir),
	}

	entries := Trace(fs, roots, &opts)

	var runReportEntry, reportViewEntry *Entry

	for i := range entries {
		e := &entries[i]
		if !e.Resolved {
			continue
		}

		absFile, _ := filepath.Abs(e.File)

		switch {
		case absFile == controllerPath && e.Function == "RunReport":
			runReportEntry = e
		case strings.HasSuffix(absFile, "report_view.cfm"):
			reportViewEntry = e
		}
	}

	if runReportEntry == nil {
		t.Fatal("expected controller.cfc::RunReport entry")
	}

	if runReportEntry.Depth != 0 {
		t.Errorf("expected controller.cfc::RunReport's call to GetReport to be depth 0 (direct), got %d", runReportEntry.Depth)
	}

	if reportViewEntry == nil {
		t.Fatal("expected report_view.cfm entry")
	}

	if reportViewEntry.Depth != 1 {
		t.Errorf("expected report_view.cfm's call to be depth 1 (indirect), got %d", reportViewEntry.Depth)
	}

	if !strings.EqualFold(reportViewEntry.Via, "RunReport") {
		t.Errorf("expected report_view.cfm entry Via = RunReport, got %q", reportViewEntry.Via)
	}

	result := FormatResult(entries, "GetReport", string(uri.File(controllerPath)), roots)

	if !strings.Contains(result.Summary, "Direct calls:") {
		t.Errorf("expected Summary to contain a Direct calls section, got:\n%s", result.Summary)
	}

	if !strings.Contains(result.Summary, "Indirect (1 hop) — via") {
		t.Errorf("expected Summary to contain an Indirect via section, got:\n%s", result.Summary)
	}
}

// TestFind_UnresolvedEntryCarriesReason verifies that when Options.Explain is
// set (the reason is resolve.Resolver.CanResolveCall's, as `unresolved` gives),
// an entry whose call couldn't be verified against the traced target carries a
// Reason string instead of just Resolved=false, and that FormatResult surfaces
// it in the "[unresolved: ...]" marker instead of a bare "[unresolved]".
func TestFind_UnresolvedEntryCarriesReason(t *testing.T) {
	dir := t.TempDir()

	content := "<cfset someUnknownVar.GetReport()>"
	if err := os.WriteFile(filepath.Join(dir, "caller.cfm"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	fs := vfs.OS{}
	roots := []string{dir}

	opts := Options{
		FuncName: "GetReport",
		Resolver: testResolver(dir),
		Explain:  true,
	}

	entries := Find(fs, roots, &opts)

	if len(entries) != 1 {
		t.Fatalf("expected 1 entry, got %d: %+v", len(entries), entries)
	}

	e := entries[0]
	if e.Resolved {
		t.Fatalf("expected entry to be unresolved, got resolved: %+v", e)
	}

	wantReason := "variable 'someUnknownVar' has no component ref (needed for someUnknownVar.GetReport())"
	if e.Reason != wantReason {
		t.Errorf("expected Reason %q, got %q", wantReason, e.Reason)
	}

	result := FormatResult(entries, "GetReport", string(uri.File(filepath.Join(dir, "x.cfm"))), roots)
	if !strings.Contains(result.Summary, "[unresolved: "+wantReason+"]") {
		t.Errorf("expected Summary to contain reason marker, got:\n%s", result.Summary)
	}
}

// TestFindCounted_ReportsFileSetSize pins the count the `refs` CLI reports as
// "filesScanned". It was declared and never assigned there, so every response
// said 0 even when it carried references.
//
// The count is the size of the walked file set, so it must include a CFML file
// that cannot contain the target (findInFiles skips parsing those) and exclude
// anything that is not CFML.
func TestFindCounted_ReportsFileSetSize(t *testing.T) {
	dir := t.TempDir()

	files := map[string]string{
		"hit.cfm":       "<cfset svc.GetReport()>",
		"alsohit.cfc":   "<cfcomponent><cffunction name=\"a\"><cfset x.GetReport()></cffunction></cfcomponent>",
		"nomention.cfm": "<cfoutput>nothing of interest here</cfoutput>",
		"notes.txt":     "GetReport is mentioned but this is not CFML",
		"styles.css":    "body { color: red }",
	}

	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	entries, scanned := FindCalls(vfs.OS{}, []string{dir}, "GetReport", testResolver(dir))

	if scanned != 3 {
		t.Errorf("expected 3 CFML files counted (including the one with no mention, excluding .txt/.css), got %d", scanned)
	}

	if len(entries) == 0 {
		t.Error("expected the search to still return its references")
	}
}

// TestFindCounted_CountsAnEmptyResultToo is the case the bug hid behind: a
// search that finds nothing must still say how much ground it covered, so
// "nothing found" can be told apart from "nothing searched".
func TestFindCounted_CountsAnEmptyResultToo(t *testing.T) {
	dir := t.TempDir()

	if err := os.WriteFile(filepath.Join(dir, "a.cfm"), []byte("<cfoutput>x</cfoutput>"), 0o600); err != nil {
		t.Fatal(err)
	}

	entries, scanned := FindComponentRefs(vfs.OS{}, []string{dir}, "app.models.Nothing", testResolver(dir))

	if len(entries) != 0 {
		t.Fatalf("expected no entries, got %d", len(entries))
	}

	if scanned != 1 {
		t.Errorf("expected 1 file counted, got %d", scanned)
	}
}

// TestFindStillReturnsEntriesOnly guards the wrapper that drops the count, so
// the existing Find callers keep their single-value signature.
func TestFindStillReturnsEntriesOnly(t *testing.T) {
	dir := t.TempDir()

	if err := os.WriteFile(filepath.Join(dir, "a.cfm"), []byte("<cfset svc.GetReport()>"), 0o600); err != nil {
		t.Fatal(err)
	}

	if entries := Find(vfs.OS{}, []string{dir}, &Options{FuncName: "GetReport", Resolver: testResolver(dir)}); len(entries) != 1 {
		t.Errorf("expected 1 entry from Find, got %d", len(entries))
	}
}

// TestFindPopulatesCallTextLazily covers the lazy line split.
//
// The split used to run for every file that merely *contained* the target name,
// billing each one for a slice only a matching call ever reads. It now happens
// on first use, so this pins the thing that laziness could plausibly break:
// Entry.Call must still carry the source line, including on a second call in
// the same file (the memo must be reused, not re-split) and on the last line of
// a file with no trailing newline.
//
// The saving itself is deliberately not asserted. It is real but modest -- a
// no-match 2,000-line file drops from 140,944 to 108,176 B/op, one alloc fewer
// -- and parsing dominates the rest, so every threshold that separates the two
// is tuned to the parser's current per-line cost and would pass either way once
// that drifts. A test that cannot fail on the regression is worse than none.
func TestFindPopulatesCallTextLazily(t *testing.T) {
	dir := t.TempDir()

	// Two calls in one file, the second on the final line with no newline after.
	content := "<cfset a = svc.GetReport()>\n<cfset ignored = 1>\n<cfset b = svc.GetReport()>"
	if err := os.WriteFile(filepath.Join(dir, "caller.cfm"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	entries := Find(vfs.OS{}, []string{dir}, &Options{FuncName: "GetReport", Resolver: testResolver(dir)})
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d: %+v", len(entries), entries)
	}

	for i, want := range []string{
		"<cfset a = svc.GetReport()>",
		"<cfset b = svc.GetReport()>",
	} {
		if entries[i].Call != want {
			t.Errorf("entry %d call text = %q, want %q", i, entries[i].Call, want)
		}
	}
}

func TestOptionsIsSourceFollowsAlsoSources(t *testing.T) {
	opts := &Options{FuncName: "f", SourceFile: "/w/A.cfc", AlsoSources: []string{"/w/B.cfc"}}
	if !opts.isSource("/w/B.cfc") || !opts.isSource("/w/A.cfc") || opts.isSource("/w/C.cfc") {
		t.Fatal("isSource does not follow SourceFile and AlsoSources")
	}
}

func TestRepeatedComponentCallsKeepTheirSourceAndLocation(t *testing.T) {
	dir := t.TempDir()
	for file, src := range map[string]string{
		"A.cfc": "component {function foo(){} function bar(){}}",
		"B.cfc": "component {function foo(){} function bar(){}}",
		"page.cfm": `<cfscript>
 a=new A(); b=new B();
 a.foo(); a.foo();
 b.foo(); b.foo();
 b.bar(); b.bar();
 a.foo();
 </cfscript>`,
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	a, b := filepath.Join(dir, "A.cfc"), filepath.Join(dir, "B.cfc")
	for _, tc := range []struct {
		source string
		count  int
	}{{a, 3}, {b, 2}} {
		got := findManyInFile(vfs.OS{}, filepath.Join(dir, "page.cfm"), []string{"foo", "bar"}, tc.source, map[string][]string{"bar": {b}}, testResolver(dir))
		if len(got["foo"]) != tc.count || len(got["bar"]) != 2 {
			t.Fatalf("%s: %+v", tc.source, got)
		}

		for key, entries := range got {
			if entries[0].Start == entries[1].Start || entries[0].Line != entries[1].Line {
				t.Errorf("%s: %+v", key, entries)
			}
		}
	}
}
