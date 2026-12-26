// The names of a function that a line of it can use: not a callback's own.

package parser

import (
	"slices"
	"strings"
)

// VisibleFuncVars is FuncVars for a line of the function: without the names
// written only in callbacks the line is not in, whose variables and parameters
// are their own. A name the function writes anywhere else is kept, whichever
// of the two declares it, and so is every name of a tag function or of one
// whose brackets do not match yet.
func (pr *ParseResult) VisibleFuncVars(scope FuncScope, line int) []string {
	vars := pr.FuncVars(scope.Start, scope.End)
	if len(vars) == 0 {
		return vars
	}

	content, lines := pr.Content, pr.lineStartsTable()
	from, to := lines.Span(scope.Start, scope.End, len(content))
	lineAt, lineEnd := lines.Span(line, line, len(content))

	if from < 0 || lineAt < 0 || !pr.scriptText(from, to) {
		return vars
	}

	others := slices.DeleteFunc(closuresIn(content, from, to), func(sc renameScope) bool {
		return sc.paramsAt < lineEnd && sc.bodyEnd >= lineAt
	})
	if len(others) == 0 {
		return vars
	}

	slices.SortFunc(others, func(a, b renameScope) int { return a.paramsAt - b.paramsAt })

	written := map[string]bool{}
	next, end := 0, -1

	toks := scriptTokens(content[from:to])
	for i, t := range toks {
		at := from + t.Offset
		for next < len(others) && others[next].paramsAt <= at {
			end = max(end, others[next].bodyEnd)
			next++
		}

		if at <= end {
			continue
		}

		switch t.Kind {
		case TokIdent:
			// `row.name` writes a member, `local.name` the variable.
			if i > 1 && toks[i-1].Kind == TokDot && !strings.EqualFold(toks[i-2].Value, "local") && !strings.EqualFold(toks[i-2].Value, "arguments") {
				continue
			}

			written[strings.ToLower(t.Value)] = true
		case TokString:
			// `local[ "x" ]`, and a tag's `name="q"`.
			written[strings.ToLower(strings.Trim(t.Value, `"'`))] = true
		default:
		}
	}

	return slices.DeleteFunc(slices.Clone(vars), func(name string) bool { return !written[strings.ToLower(name)] })
}

// scriptText reports whether content[from:to] is all in one script region.
func (pr *ParseResult) scriptText(from, to int) bool {
	return slices.ContainsFunc(pr.scriptRegions(), func(r Region) bool {
		return r.Kind == RegionScript && r.Offset <= from && to <= r.Offset+len(r.Text)
	})
}
