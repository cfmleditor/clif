package unresolved

import (
	"path/filepath"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/lint"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/resolve"
)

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

		lineTab := parser.NewLineTable(text)
		out := make([]lint.UnresolvedFinding, 0, len(calls)+len(open))

		for i := range calls {
			c := &calls[i]
			out = append(out, lint.UnresolvedFinding{
				Line:     int(c.Line) + 1,
				Column:   callColumn(lineTab, text, c),
				Message:  c.CallText() + " (" + c.Explanation() + ")",
				Function: c.Caller,
			})
		}

		for i := range open {
			p := open[i]
			c := &p.entry
			out = append(out, lint.UnresolvedFinding{
				Line:     int(c.Line) + 1,
				Column:   callColumn(lineTab, text, c),
				Message:  c.CallText() + " (" + c.Explanation() + ")",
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

// callColumn is the 1-based column, in UTF-16 units, of the method c calls on
// its line, or 1 when the line does not name it (a missing base's entry, say).
func callColumn(lineTab parser.LineTable, text string, c *Call) int {
	if c.Function == "" {
		return 1
	}

	line, ok := lineTab.Line(text, int(c.Line))
	if !ok {
		return 1
	}

	from := 0

	if c.Variable != "" {
		if at := lex.IndexFold(line, c.Variable); at >= 0 {
			from = at + len(c.Variable)
		}
	}

	if at := lex.IndexFoldFrom(line, c.Function, from); at >= 0 {
		return lex.UTF16Len(line[:at]) + 1
	}

	return 1
}
