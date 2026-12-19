package unresolved

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lint"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/resolve"
)

// CheckFile reports the unresolved calls in one file's content, as Scan
// reports them for that file, against resolver, whose index must already hold
// the workspace. Calls left open by the scan are settled at once against the
// index as it is. No inline suppression is applied: the lint rule UNRESOLVED
// (LintChecker) leaves that to the lint engine.
func CheckFile(resolver *resolve.Resolver, file, content string, opt *Options) []Call {
	out, _, open := checkContent(resolver, file, content, opt)

	for i := range open {
		p := &open[i]
		if verdict, _ := p.pending.Settle(p.resolver); verdict == resolve.Unresolved {
			out = append(out, p.entry)
		}
	}

	slices.SortFunc(out, func(a, b Call) int {
		return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(a.Function, b.Function), cmp.Compare(a.Variable, b.Variable))
	})

	return out
}

// LintChecker is the lint rule UNRESOLVED's check (lint.UnresolvedChecker):
// each unresolved call in a file, its message the known-issues report's
// `call (reason)`. build gives the resolver, whose index must hold the
// workspace, and the options the calls are classified with; it is called for
// every file, so a caller that must build the index wraps it in
// sync.OnceValues, and then a run that never reaches the rule builds none. A
// nil resolver reports nothing (an editor still indexing, say).
func LintChecker(build func() (*resolve.Resolver, *Options)) lint.UnresolvedChecker {
	return func(file string, content []byte) []lint.UnresolvedFinding {
		r, opt := build()
		if r == nil {
			return nil
		}

		if opt == nil {
			opt = &Options{}
		}

		text, isText := cfpath.AsTextString(string(content))
		if !isText {
			return nil
		}

		// The index names files by absolute path; a lint run may not.
		if abs, err := filepath.Abs(file); err == nil {
			file = abs
		}

		calls, _, open := checkContent(opt.resolverFor(r, file), file, text, opt)
		if len(calls) == 0 && len(open) == 0 {
			return nil
		}

		lines := strings.Split(text, "\n")
		out := make([]lint.UnresolvedFinding, 0, len(calls)+len(open))

		for i := range calls {
			c := &calls[i]
			out = append(out, lint.UnresolvedFinding{
				Line:     int(c.Line) + 1,
				Column:   callColumn(lines, c),
				Message:  c.CallText() + " (" + c.Reason + ")",
				Function: c.Caller,
			})
		}

		for i := range open {
			p := open[i]
			c := &p.entry
			out = append(out, lint.UnresolvedFinding{
				Line:     int(c.Line) + 1,
				Column:   callColumn(lines, c),
				Message:  c.CallText() + " (" + c.Reason + ")",
				Function: c.Caller,
				Pending: func() bool {
					verdict, _ := p.pending.Settle(p.resolver)

					return verdict == resolve.Unresolved
				},
			})
		}

		return out
	}
}

// callColumn is the 1-based column of the method c calls on its line, or 1
// when the line does not name it (a missing base's entry, say).
func callColumn(lines []string, c *Call) int {
	if int(c.Line) >= len(lines) || c.Function == "" {
		return 1
	}

	line := strings.ToLower(lines[c.Line])
	from := 0

	if c.Variable != "" {
		if at := strings.Index(line, strings.ToLower(c.Variable)); at >= 0 {
			from = at + len(c.Variable)
		}
	}

	if at := strings.Index(line[from:], strings.ToLower(c.Function)); at >= 0 {
		return from + at + 1
	}

	return 1
}
