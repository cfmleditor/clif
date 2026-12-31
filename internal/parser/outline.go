package parser

import (
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
)

// outlineBytes are the characters that can move where a function, a comment or
// a string ends. A `(` or `[` left open takes in what follows it, so what closes
// it counts as much. A `#` in a string opens an expression, whose quotes do not
// end the string, and a backtick the SQL of a script's query.
const outlineBytes = "{}()[]\"'<>/*-#`"

// noteOutlineEdit records whether an edit on line, inside the function idx, could have
// changed the file's functions: where they end, how many there are, or this
// one's arguments, which are inside it when they are written on lines of their
// own. applyEdit keeps what the last parse read of all that, so it is out of
// date until a reparse. old is the text before the edit, which replaced removed
// bytes at off with inserted. Called before the scopes are shifted.
func (pr *ParseResult) noteOutlineEdit(idx, line int, old string, off, removed int, inserted string) {
	if pr.outlineDue || off < 0 || off+removed > len(old) {
		return
	}

	if pr.outlineDue = pr.movesOutline(idx, line, old, off, removed, inserted); pr.outlineDue && pr.outlineBase == nil {
		base := pairing(old)
		pr.outlineBase = &base
	}
}

// movesOutline is noteOutlineEdit's question.
func (pr *ParseResult) movesOutline(idx, line int, old string, off, removed int, inserted string) bool {
	if strings.ContainsAny(inserted, outlineBytes) || strings.ContainsAny(old[off:off+removed], outlineBytes) {
		return true
	}

	// `function` written before a name, or taken away, whose braces were there.
	if outlineWord(old, off, removed) || outlineWord(pr.Content, off, len(inserted)) {
		return true
	}

	// A function written on one line with the edit moves by columns, or by a
	// line break before it, which shifting whole lines does not follow.
	for i := range pr.Scopes {
		if s := &pr.Scopes[i]; i != idx && (s.Start == line || s.End == line) {
			return true
		}
	}

	start := posOffset(old, pr.Scopes[idx].Start, 0)

	return start >= 0 && start < off && inArguments(old[start:off])
}

// outlineWord reports whether the n bytes of text at off, with the rest of the
// words they start and end in, hold a word that opens a function or its script.
func outlineWord(text string, off, n int) bool {
	from, to := off, off+n
	for from > 0 && lex.IsWord(text[from-1]) {
		from--
	}

	for to < len(text) && lex.IsWord(text[to]) {
		to++
	}

	word := strings.ToLower(text[from:to])

	return strings.Contains(word, "function") || strings.Contains(word, "cfscript")
}

// inArguments reports whether head, a function's text from its first line to an
// edit, stops among its arguments: before a script function's `{`, or inside a
// <cfargument>.
func inArguments(head string) bool {
	if last := strings.LastIndexByte(head, '<'); last >= 0 && indexCFTag(head[last:], "cfargument") == 0 {
		return true
	}

	if indexCFTag(head, "cffunction") >= 0 {
		return false
	}

	sc := NewScriptScanner(head)

	for depth := 0; ; {
		switch sc.NextSkipComments().Kind {
		case TokEOF:
			return true
		case TokLParen:
			depth++
		case TokRParen:
			depth--
		case TokLBrace:
			if depth == 0 {
				return false
			}
		default:
		}
	}
}

// OutlineDue reports whether edits since the last parse could have changed the
// file's functions. The parse still answers from before them.
func (pr *ParseResult) OutlineDue() bool { return pr.outlineDue }

// OutlineSettled reports whether the text's brackets, or its cffunction tags and
// CFML comments, pair up. Code being typed often has one still open, and a
// parse of it then takes the functions that follow for part of this one. A
// text that did not pair up before it was edited either (`<!-- note --->`) is
// settled once it is back to that: it would be waited for without end.
func (pr *ParseResult) OutlineSettled() bool {
	now := pairing(pr.Content)

	return now == [3]int{} || pr.outlineBase != nil && now == *pr.outlineBase
}

// pairing is zero for a text whose functions' ends pair up with their starts,
// and otherwise by how much they do not: for tags, the cffunctions and the
// comments left open; for script, the braces left open, the most closed before
// they were opened, and the other brackets left open.
func pairing(text string) [3]int {
	if !IsScriptSource(text) {
		return [3]int{
			countCFTag(text, "cffunction") - countCFTag(text, "/cffunction"),
			strings.Count(text, "<!---") - strings.Count(text, "--->"),
		}
	}

	sc := NewScriptScanner(text)

	for depth, lowest, brackets := 0, 0, 0; ; {
		switch sc.NextSkipComments().Kind {
		case TokEOF:
			return [3]int{depth, lowest, brackets}
		case TokLParen, TokLBracket:
			brackets++
		case TokRParen, TokRBracket:
			brackets--
		case TokLBrace:
			depth++
		case TokRBrace:
			depth--
			lowest = min(lowest, depth)
		default:
		}
	}
}

// countCFTag is how many tags in s start with name.
func countCFTag(s, name string) int {
	n := 0

	for {
		i := indexCFTag(s, name)
		if i < 0 {
			return n
		}

		n++
		s = s[i+1:]
	}
}
