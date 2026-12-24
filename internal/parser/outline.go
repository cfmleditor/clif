package parser

import (
	"strings"
)

// outlineBytes are the characters that can move where a function, a comment or
// a string ends.
const outlineBytes = "{}\"'<>/*-"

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

	if strings.ContainsAny(inserted, outlineBytes) || strings.ContainsAny(old[off:off+removed], outlineBytes) {
		pr.outlineDue = true

		return
	}

	// A function written on one line with the edit moves by columns, or by a
	// line break before it, which shifting whole lines does not follow.
	for i := range pr.Scopes {
		if s := &pr.Scopes[i]; i != idx && (s.Start == line || s.End == line) {
			pr.outlineDue = true

			return
		}
	}

	if start := posOffset(old, pr.Scopes[idx].Start, 0); start >= 0 && start < off {
		pr.outlineDue = inArguments(old[start:off])
	}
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

// OutlineSettled reports whether the text's braces, or its cffunction tags and
// CFML comments, pair up. Code being typed often has one still open, and a
// parse of it then takes the functions that follow for part of this one.
func (pr *ParseResult) OutlineSettled() bool {
	if !IsScriptSource(pr.Content) {
		return countCFTag(pr.Content, "cffunction") == countCFTag(pr.Content, "/cffunction") &&
			strings.Count(pr.Content, "<!---") == strings.Count(pr.Content, "--->")
	}

	sc := NewScriptScanner(pr.Content)

	for depth := 0; ; {
		switch sc.NextSkipComments().Kind {
		case TokEOF:
			return depth == 0
		case TokLBrace:
			depth++
		case TokRBrace:
			depth--

			if depth < 0 {
				return false
			}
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
