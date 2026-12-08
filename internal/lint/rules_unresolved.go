package lint

import (
	"path/filepath"

	"github.com/cfmleditor/clif/internal/lint/report"
)

// UnresolvedCode is the rule that reports the calls `clif unresolved` reports.
const UnresolvedCode = "UNRESOLVED"

// UnresolvedFinding is one call the resolver could not follow, as the rule
// UNRESOLVED reports it: a 1-based line and column, and the message `clif
// unresolved --known-issues` gives the call, `call (reason)`; Function is
// the function the call is in, when it is in one.
type UnresolvedFinding struct {
	Line     int
	Column   int
	Message  string
	Function string
}

// UnresolvedChecker reports the unresolved calls in one file's content. It is
// given to the runner (AttachUnresolvedChecker) by a caller that can resolve
// the workspace: package unresolved's LintChecker, which builds the workspace
// index the first time it is called, so a run that never reaches the rule
// builds none. It must be safe to call from several goroutines.
type UnresolvedChecker func(file string, content []byte) []UnresolvedFinding

func init() {
	DefaultRegistry.Register(Rule{
		Code:            UnresolvedCode,
		DefaultSeverity: "WARNING",
		Check:           checkUnresolved,
		OptIn:           true,
	})
}

// checkUnresolved reports each call in the file the resolver cannot follow to
// a definition: what `clif unresolved` reports for the file, with the same
// message. clif's own rule, and opt-in (Rule.OptIn): resolving a call reads
// the whole workspace, so it runs only where the lint config names it. With
// no checker attached (a caller with no workspace) it reports nothing.
func checkUnresolved(fc *FileContext) []report.Issue {
	if fc.Unresolved == nil {
		return nil
	}

	findings := fc.Unresolved(fc.Path, fc.Content)
	if len(findings) == 0 {
		return nil
	}

	out := make([]report.Issue, 0, len(findings))

	for _, f := range findings {
		out = append(out, report.Issue{
			Message: f.Message,
			Locations: []report.Location{{
				File:     fc.Path,
				FileName: filepath.Base(fc.Path),
				Line:     f.Line,
				Column:   f.Column,
				Message:  f.Message,
				Function: f.Function,
			}},
		})
	}

	return out
}
