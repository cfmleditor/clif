// Package report holds a lint run's results and everything written from them,
// whichever engine produced them: the native rules in internal/lint or the
// CFLint binary internal/cflint runs. A run's issues keep CFLint's JSON schema,
// which both engines report in, and the writers here (text, JSON, SARIF,
// Sonar, the known-issues reports) read only that, so the output is the same
// whichever engine ran.
//
// It imports neither engine: internal/cflint and internal/lint import it.
package report

import (
	"cmp"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"

	"go.lsp.dev/protocol"
)

// UnreadError is what a run could not read among the files it was given. The
// run is returned beside it, with what the others hold.
type UnreadError struct {
	Errs []error
}

func (e *UnreadError) Error() string { return errors.Join(e.Errs...).Error() }

// Unwrap gives each file's own error.
func (e *UnreadError) Unwrap() []error { return e.Errs }

// Issue represents a single lint issue, in CFLint's JSON schema.
type Issue struct {
	Severity  string     `json:"severity"`
	ID        string     `json:"id"`
	Message   string     `json:"message"`
	Locations []Location `json:"locations"`
}

// Location represents where an issue occurs.
type Location struct {
	File     string `json:"file"`
	FileName string `json:"fileName"`
	Function string `json:"function"`
	Column   int    `json:"column"`
	Line     int    `json:"line"`
	Message  string `json:"message"`
	Variable string `json:"variable"`
	// Expression is the source CFLint reports the issue against; Offset is
	// its character offset in the file. Both are carried for the text and
	// JSON reports, which print them as CFLint does.
	Expression string `json:"expression"`
	Offset     int    `json:"offset"`
}

// Run is a whole lint run's result, as CFLint reports it, merged across the
// several CFLint processes one run takes: the issues at or above the runner's
// severity floor, and the totals CFLint's own reports print.
type Run struct {
	// Version is CFLint's, as its JSON report gives it.
	Version string
	// Issues hold one location each, ordered by file, line, column and rule,
	// so the same project gives the same report.
	Issues []RunIssue
	// TotalFiles and TotalLines are what CFLint read.
	TotalFiles int
	TotalLines int
}

// RunIssue is one issue, parsed, together with CFLint's JSON for it, which the
// JSON report passes through unchanged so a consumer of CFLint's own schema
// reads every field it always did.
type RunIssue struct {
	Issue

	Raw json.RawMessage
}

// Source is a file's path and the content to lint under it: what is staged,
// say, rather than what is on disk. CFLint reads .cflintrc and resolves
// @CFLintIgnore against the path, so they apply as they would to the file.
type Source struct {
	Path    string
	Content []byte
}

// Add takes in the findings and totals of other, a run over other files. The
// issues are in order again after a Sort.
func (run *Run) Add(other *Run) {
	if run.Version == "" {
		run.Version = other.Version
	}

	run.Issues = append(run.Issues, other.Issues...)
	run.TotalFiles += other.TotalFiles
	run.TotalLines += other.TotalLines
}

// Sort orders the issues by file, line, column and rule. The processes of one
// run finish in any order, so without it the same project gave a differently
// ordered report each time.
func (run *Run) Sort() {
	slices.SortStableFunc(run.Issues, func(a, b RunIssue) int {
		la, lb := FirstLocation(&a.Issue), FirstLocation(&b.Issue)

		return cmp.Or(
			cmp.Compare(la.File, lb.File),
			cmp.Compare(la.Line, lb.Line),
			cmp.Compare(la.Column, lb.Column),
			cmp.Compare(a.ID, b.ID),
		)
	})
}

// FirstLocation is where an issue is, for ordering: CFLint gives each issue
// one location, but an empty list must not panic.
func FirstLocation(issue *Issue) Location {
	if len(issue.Locations) == 0 {
		return Location{}
	}

	return issue.Locations[0]
}

// Diagnostics is the run as editor diagnostics keyed by file, the shape the
// known-issues report is written from.
func (run *Run) Diagnostics() map[string][]protocol.Diagnostic {
	out := map[string][]protocol.Diagnostic{}

	issues := make([]Issue, 0, len(run.Issues))
	for i := range run.Issues {
		issues = append(issues, run.Issues[i].Issue)
	}

	EachDiagnostic(issues, NoSeverityFloor, func(file string, d protocol.Diagnostic) {
		file = filepath.Clean(file)
		out[file] = append(out[file], d)
	})

	return out
}

// KeepLines drops every issue not on one of lines (by cleaned path, then
// 1-based line), returning how many it dropped.
func (run *Run) KeepLines(lines map[string]map[int]bool) int {
	kept := run.Issues[:0]

	for i := range run.Issues {
		loc := FirstLocation(&run.Issues[i].Issue)
		if lines[filepath.Clean(loc.File)][loc.Line] {
			kept = append(kept, run.Issues[i])
		}
	}

	dropped := len(run.Issues) - len(kept)
	run.Issues = kept

	return dropped
}
