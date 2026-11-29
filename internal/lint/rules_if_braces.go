package lint

import (
	"strings"

	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/parser"
)

func init() {
	DefaultRegistry.Register(Rule{
		Code:            "IF_WITHOUT_BRACES",
		DefaultSeverity: "WARNING",
		Check:           checkIfWithoutBraces,
	})
}

// checkIfWithoutBraces flags a script `if (...)` or `else if (...)` (and
// Lucee's `elseif (...)`) whose body is a single statement rather than a
// `{ ... }` block: `if (x) doThing();`. A second statement added under it
// later runs whatever the condition, which reads as if it were guarded.
// clif's own rule; CFLint has none like it.
func checkIfWithoutBraces(fc *FileContext) []report.Issue {
	var out []report.Issue

	for _, r := range fc.Regions() {
		if r.Kind != parser.RegionScript || parser.IndexFold(r.Text, "if") < 0 {
			continue
		}

		toks := scanCFMLScriptTokens(r.Text)

		for i := range toks {
			kw := toks[i]
			if kw.Kind != parser.TokIdent || (i > 0 && toks[i-1].Kind == parser.TokDot) {
				continue
			}

			low := strings.ToLower(kw.Value)
			if low != "if" && low != "elseif" {
				continue
			}

			if tokAt(toks, i+1).Kind != parser.TokLParen {
				continue
			}

			end := skipParenGroup(toks, i+1)
			if end < 0 || end >= len(toks) || toks[end].Kind == parser.TokLBrace {
				continue
			}

			label := "if"
			if low == "elseif" || (i > 0 && toks[i-1].Kind == parser.TokIdent && strings.EqualFold(toks[i-1].Value, "else")) {
				label = "else if"
			}

			out = append(out, fc.IssueAt(r.Offset+kw.Offset, "The body of an "+label+" statement should be wrapped in curly braces.", kw.Value))
		}
	}

	return out
}

// skipParenGroup returns the index just past the `)` matching the `(` at
// toks[open], or -1 when it is never closed.
func skipParenGroup(toks []parser.Token, open int) int {
	depth := 0

	for j := open; j < len(toks); j++ {
		switch toks[j].Kind {
		case parser.TokLParen:
			depth++
		case parser.TokRParen:
			depth--
			if depth == 0 {
				return j + 1
			}
		default:
		}
	}

	return -1
}
