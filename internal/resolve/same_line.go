package resolve

import (
	"math"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// lineColumn is the 1-based byte column of the call on line, or MaxUint32, past
// everything on it, when the call has no place there: the caller asked about a
// line only.
func lineColumn(pr *parser.ParseResult, line uint32, call *parser.CallSite) uint32 {
	if call == nil || !call.HasSpan {
		return math.MaxUint32
	}

	start, ok := lineOffset(pr.Content, int(line))
	at := int(call.StartByte)

	if !ok || at < start || at > len(pr.Content) {
		return math.MaxUint32
	}

	if next, more := lineOffset(pr.Content, int(line)+1); more && at >= next {
		return math.MaxUint32
	}

	return uint32(at-start) + 1 //nolint:gosec // an offset in a text of at most 32MB
}

// madeBefore reports whether ref's assignment comes before column col of line.
// One on the line itself whose own column is not known counts as before.
func madeBefore(ref *parser.ComponentRef, line, col uint32) bool {
	return ref.Line < line || ref.Line == line && ref.Col < col
}

// laterRef is which of two assignments to one variable, both before the use, a
// use reads: the later. Of two on one line it is the later column, or either
// when a branch starts or ends between them (`if ( a ) x = …; else x = …;`),
// and the one found first when a column is not known.
func laterRef(pr *parser.ParseResult, best, ref *parser.ComponentRef) *parser.ComponentRef {
	switch {
	case best == nil || ref.Line > best.Line:
		return ref
	case ref.Line < best.Line || ref.Col == 0 || best.Col == 0 || ref.Col == best.Col:
		return best
	}

	first, second := best, ref
	if first.Col > second.Col {
		first, second = second, first
	}

	if !branchBetween(pr.Content, first, second) {
		return second
	}

	return eitherRef(best, first, second)
}

// eitherRef is best holding what a or b holds, or best alone when one of them
// is no component a union can name.
func eitherRef(best, a, b *parser.ComponentRef) *parser.ComponentRef {
	for _, ref := range []*parser.ComponentRef{a, b} {
		if ref.Component == "" || strings.HasPrefix(ref.Component, "$") || strings.HasPrefix(ref.Component, parser.NativeTypePrefix) {
			return best
		}
	}

	comps := append(strings.Split(a.Component, "|"), strings.Split(b.Component, "|")...)
	slices.Sort(comps)

	joined := *best
	joined.Component = strings.Join(slices.Compact(comps), "|")

	return &joined
}

// branchBetween reports whether code between two assignments on one line may
// run one without the other: a block's brace, or a word or tag that starts or
// ends a branch.
func branchBetween(content string, first, second *parser.ComponentRef) bool {
	start, ok := lineOffset(content, int(first.Line))
	from, to := start+int(first.Col)-1, start+int(second.Col)-1

	if !ok || from < 0 || to > len(content) || from > to {
		return true
	}

	for _, t := range allTokens(content[from:to]) {
		switch t.Kind {
		case parser.TokLBrace, parser.TokRBrace:
			return true
		case parser.TokIdent:
			switch strings.TrimPrefix(strings.ToLower(t.Value), "cf") {
			case "if", "elseif", "defaultcase", "loop", "output", "else", "case", "default", "for", "while", "do", "try", "catch", "finally", "switch":
				return true
			}
		default:
		}
	}

	return false
}
