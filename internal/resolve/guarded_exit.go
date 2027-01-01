package resolve

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

// A negated check whose branch leaves the function guards what comes after
// its if as well as the block of an unnegated one guards what is inside it:
//
//	<cfif NOT structKeyExists( variables.user, "hasRole" )>
//		<cfreturn false>
//	</cfif>
//	<cfreturn variables.user.hasRole( arguments.role )>
//
// The check must be the whole condition, of a <cfif> or <cfelseif> (every
// branch before which leaves too) or of a script `if` that is no `else if`;
// the branch must end in a return, a throw or an abort; and the call must be
// after the branch, in the block the if is in or in a later branch of it. A
// branch made of anything else, a call in another block (a sibling case, a
// catch, an outer else), or a check joined to another condition is not read.

// exitStatements are the statements that end a branch by leaving the
// function or the request, in tags (cf prefixed) and in script.
var exitStatements = map[string]bool{
	"return": true, "throw": true, "rethrow": true, "abort": true,
	"cfreturn": true, "cfthrow": true, "cfrethrow": true, "cfabort": true,
}

// exitGuard reports whether the check at text[from:to] is negated, ends a
// branch that leaves, and the end of text is reached only past that branch.
// text runs from the function's start to the call, as for guards.
func exitGuard(text string, from, to int) bool {
	head := text[:from]
	if strings.HasSuffix(head, ".") {
		head = strings.TrimRight(head, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_$.")
	}

	if !negatedGuard(head) {
		return false
	}

	cond := withoutNegation(head)
	if isTagGuard(cond) {
		return tagExitGuard(cond, text[to:])
	}

	return scriptExitGuard(cond, text[to:])
}

// withoutNegation is before, which ends in a negation, without it and the
// space before it.
func withoutNegation(before string) string {
	before = strings.TrimRight(before, " \t\r\n")
	if strings.HasSuffix(before, "!") {
		return strings.TrimRight(before[:len(before)-1], " \t\r\n")
	}

	return strings.TrimRight(before[:len(before)-len("not")], " \t\r\n")
}

// cfTag is one CF tag in a text: where it starts and ends, its lowercased name
// with the cf, and whether it closes (</cfif>) or closes itself (<cfset />).
type cfTag struct {
	start, end   int
	name         string
	closing, own bool
}

// cfTags lists the CF tags of s in order, stepping over CFML comments. A tag
// ends at the first > after it, which is good enough for the tags it is read
// for: the block tags and the exits.
func cfTags(s string) []cfTag {
	l := strings.ToLower(s)

	var out []cfTag

	for i := 0; i < len(l); {
		lt := strings.IndexByte(l[i:], '<')
		if lt < 0 {
			break
		}

		at := i + lt
		if strings.HasPrefix(l[at:], "<!---") {
			end := strings.Index(l[at+5:], "--->")
			if end < 0 {
				break
			}

			i = at + 5 + end + 4

			continue
		}

		tag := cfTag{start: at}
		p := at + 1

		if p < len(l) && l[p] == '/' {
			tag.closing = true
			p++
		}

		if !strings.HasPrefix(l[p:], "cf") {
			i = at + 1

			continue
		}

		q := p
		for q < len(l) && lex.IsIdent(l[q]) {
			q++
		}

		tag.name = l[p:q]

		gt := strings.IndexByte(l[q:], '>')
		if gt < 0 {
			tag.end = len(l)
		} else {
			tag.end = q + gt + 1
			tag.own = strings.HasSuffix(strings.TrimRight(l[q:q+gt], " \t\r\n"), "/")
		}

		out = append(out, tag)
		i = tag.end
	}

	return out
}

// tagExitGuard reads a negated check in a <cfif> or <cfelseif>: before is the
// text up to the negation, after the text from the end of the check to the
// call.
func tagExitGuard(before, after string) bool {
	open := strings.LastIndex(strings.ToLower(before), "<cf")
	if name := strings.ToLower(before[open+1:]); name != "cfif" && name != "cfelseif" {
		return false
	} else if name == "cfelseif" && !earlierBranchesExit(before[:open]) {
		return false
	}

	// The check is the whole condition.
	rest := strings.TrimLeft(after, " \t\r\n")
	if !strings.HasPrefix(rest, ">") {
		return false
	}

	rest = rest[1:]
	tags := cfTags(rest)
	depth := 0

	for i, t := range tags {
		switch {
		case t.name == "cfif" && t.closing && depth > 0:
			depth--
		case t.name == "cfif" && !t.closing && !t.own:
			depth++
		case depth == 0 && (t.name == "cfelse" || t.name == "cfelseif" || t.name == "cfif" && t.closing):
			return branchExits(rest[:t.start]) && sameBlock(tags[i:])
		}
	}

	return false
}

// earlierBranchesExit reports whether every branch of the <cfif> that text
// ends inside, up to the end of text, ends by leaving.
func earlierBranchesExit(text string) bool {
	tags := cfTags(text)
	depth := 0
	ends := []int{len(text)} // where each branch ends, last first

	for _, t := range slices.Backward(tags) {
		switch {
		case t.name == "cfif" && t.closing:
			depth++
		case t.name == "cfif" && !t.own && depth > 0:
			depth--
		case t.name == "cfif" && !t.own:
			return branchExits(text[t.end:ends[len(ends)-1]])
		case depth == 0 && t.name == "cfelseif":
			if !branchExits(text[t.end:ends[len(ends)-1]]) {
				return false
			}

			ends = append(ends, t.start)
		case depth == 0 && t.name == "cfelse":
			return false
		}
	}

	return false
}

// branchExits reports whether the body of a tag branch ends with a tag that
// leaves: <cfreturn>, <cfthrow>, <cfrethrow> or <cfabort>.
func branchExits(body string) bool {
	tags := cfTags(body)
	if len(tags) == 0 {
		return false
	}

	last := tags[len(tags)-1]

	return !last.closing && exitStatements[last.name] && strings.TrimSpace(body[last.end:]) == ""
}

// sameBlock reports whether tags, which start at the tag ending the guard's
// branch, never leave the block the guard's <cfif> is in: no tag closes
// a block opened before them, and no else, case or catch moves to another
// branch of one.
func sameBlock(tags []cfTag) bool {
	open := map[string]int{"cfif": 1}

	for _, t := range tags {
		switch {
		case t.own:
		case t.closing:
			if open[t.name] == 0 {
				return false
			}

			open[t.name]--
		case t.name == "cfelse" || t.name == "cfelseif":
			if open["cfif"] == 0 {
				return false
			}
		case t.name == "cfcase" || t.name == "cfdefaultcase":
			if open["cfswitch"] == 0 {
				return false
			}

			open[t.name]++
		case t.name == "cfcatch" || t.name == "cffinally":
			if open["cftry"] == 0 {
				return false
			}

			open[t.name]++
		default:
			open[t.name]++
		}
	}

	return true
}

// scriptExitGuard reads a negated check in a script `if`: before is the text
// up to the negation, after the text from the end of the check to the call.
func scriptExitGuard(before, after string) bool {
	b := strings.TrimRight(before, " \t\r\n")
	if !strings.HasSuffix(b, "(") {
		return false
	}

	b = strings.TrimRight(b[:len(b)-1], " \t\r\n")
	if !hasWordSuffix(b, "if") || hasWordSuffix(strings.TrimRight(b[:len(b)-2], " \t\r\n"), "else") {
		return false
	}

	sc := parser.NewScriptScanner(after)
	if sc.NextSkipComments().Kind != parser.TokRParen {
		return false
	}

	var end int

	first := sc.NextSkipComments()
	if first.Kind == parser.TokLBrace {
		var ok bool
		if end, ok = blockExits(sc); !ok {
			return false
		}
	} else {
		if first.Kind != parser.TokIdent || !exitStatements[strings.ToLower(first.Value)] {
			return false
		}

		var ok bool
		if end, ok = exitStatementEnd(sc, first); !ok {
			return false
		}
	}

	return scriptSameBlock(after[end:])
}

// blockExits reads a brace block from just past its {, and reports where it
// ends and whether its last statement leaves.
func blockExits(sc *parser.Scanner) (int, bool) {
	depth, starts := 1, true

	var last, prev parser.Token

	for {
		tok := sc.NextSkipComments()
		if depth == 1 && prev.Kind != parser.TokEOF && !isAnyWord(last, "if", "else", "for", "while", "switch", "catch", "try", "do") && sc.LineEndsStatement(prev, tok) {
			starts = true
		}

		prev = tok

		switch tok.Kind {
		case parser.TokEOF:
			return 0, false
		case parser.TokLBrace:
			depth++
		case parser.TokRBrace:
			depth--
			if depth == 0 {
				return tok.Offset + 1, last.Kind == parser.TokIdent && exitStatements[strings.ToLower(last.Value)]
			}

			starts = depth == 1
		case parser.TokSemicolon:
			starts = depth == 1
		case parser.TokNewline:
		default:
			if starts && depth == 1 {
				last, starts = tok, false
			}
		}
	}
}

// exitStatementEnd is where the statement the scanner is in ends, past its
// semicolon, outside any brackets.
func exitStatementEnd(sc *parser.Scanner, first parser.Token) (int, bool) {
	depth, prev := 0, first

	for {
		tok := sc.NextSkipComments()
		if depth == 0 && prev.Kind != parser.TokEOF && sc.LineEndsStatement(prev, tok) {
			return tok.Offset, true
		}

		prev = tok

		switch tok.Kind {
		case parser.TokEOF:
			return 0, false
		case parser.TokLParen, parser.TokLBrace, parser.TokLBracket:
			depth++
		case parser.TokRParen, parser.TokRBrace, parser.TokRBracket:
			if depth == 0 {
				return tok.Offset, true
			}

			depth--
		case parser.TokSemicolon:
			if depth <= 0 {
				return tok.Offset + 1, true
			}
		default:
		}
	}
}

// scriptSameBlock reports whether text, from the end of the guard's branch to
// the call, never leaves the block the guard's if is in: no } closes a block
// opened before it, and no case label starts another branch of a switch.
func scriptSameBlock(text string) bool {
	sc := parser.NewScriptScanner(text)
	depth := 0

	for {
		tok := sc.NextSkipComments()

		switch tok.Kind {
		case parser.TokEOF:
			return true
		case parser.TokLBrace:
			depth++
		case parser.TokRBrace:
			if depth == 0 {
				return false
			}

			depth--
		case parser.TokIdent:
			if depth == 0 && (strings.EqualFold(tok.Value, "case") || strings.EqualFold(tok.Value, "default")) {
				return false
			}
		default:
		}
	}
}

// hasWordSuffix reports whether s ends in word, ignoring case, as a whole word.
func hasWordSuffix(s, word string) bool {
	if len(s) < len(word) || !strings.EqualFold(s[len(s)-len(word):], word) {
		return false
	}

	return len(s) == len(word) || !lex.IsWord(s[len(s)-len(word)-1])
}
