package resolve

import (
	"math"
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

type negatedInstanceMatch struct {
	variable, component string
	checkEnd            int
}

// negativeReceiverTypeGuards recognizes early-exit and else-branch guards
// driven by a negated isInstanceOf check, e.g.
// `if ( !isInstanceOf( v, "Other" ) ) return; v.x();`
// or `<cfif not isInstanceOf( v, "Other" )><cfreturn></cfif>`.
func negativeReceiverTypeGuards(tokens []parser.Token, ifIdx, start int, delimiter parser.TokenKind, script bool) []receiverTypeGuard {
	if script && ifIdx > 0 && tokens[ifIdx-1].Kind == parser.TokIdent && strings.EqualFold(tokens[ifIdx-1].Value, "else") {
		return nil
	}

	end, checks := negativeGuardDisjuncts(tokens, start, delimiter)
	if end < 0 || len(checks) == 0 {
		return nil
	}

	var from, to int
	if script {
		from, to = negativeScriptGuardSpan(tokens, end+1, isUnbracedBody(tokens, ifIdx))
	} else {
		from, to = negativeTagGuardSpan(tokens, end+1)
	}

	if to <= from {
		return nil
	}

	condTo := tokens[end].Offset
	guards := make([]receiverTypeGuard, 0, len(checks))

	for _, check := range checks {
		condFrom := tokens[check.checkEnd-1].Offset + 1
		guards = append(guards, receiverTypeGuard{
			variable:  check.variable,
			component: check.component,
			from:      from,
			to:        to,
			condFrom:  condFrom,
			condTo:    condTo,
		})
	}

	return guards
}

// negativeGuardDisjuncts extracts top-level disjuncts (`||` / `or`) that are
// negated exact isInstanceOf checks. Because `!(A || B)` implies `!A && !B`,
// every disjunct's negation holds whenever the branch is not taken. Top-level
// conjunctions (`&&` / `and`), ternaries, or `xor` invalidate that implication.
func negativeGuardDisjuncts(tokens []parser.Token, start int, delimiter parser.TokenKind) (int, []negatedInstanceMatch) {
	depth, term := 0, start

	var checks []negatedInstanceMatch

	admit := func(end int) {
		if m, ok := negatedInstanceCheck(tokens, term, end); ok {
			checks = append(checks, m)
		}
	}

	for i := start; i < len(tokens); i++ {
		t := tokens[i]
		if t.Kind == delimiter && depth == 0 {
			if i == term {
				return -1, nil
			}

			admit(i)

			return i, checks
		}

		if t.Kind == parser.TokLBrace || t.Kind == parser.TokRBrace {
			return -1, nil
		}

		if depth == 0 {
			if isDisallowedNegGuardOp(tokens, i) {
				return -1, nil
			}

			if isOrOperator(tokens, i) {
				if i == term {
					return -1, nil
				}

				admit(i)

				if t.Kind == parser.TokPipe {
					i++
				}

				term = i + 1

				continue
			}

			if t.Kind == parser.TokPipe {
				return -1, nil
			}
		}

		switch t.Kind {
		case parser.TokLParen, parser.TokLBracket:
			depth++
		case parser.TokRParen, parser.TokRBracket:
			depth--
			if depth < 0 {
				return -1, nil
			}
		default:
		}
	}

	return -1, nil
}

func isOrOperator(tokens []parser.Token, i int) bool {
	t := tokens[i]
	if t.Kind == parser.TokIdent && strings.EqualFold(t.Value, "or") {
		return true
	}

	return t.Kind == parser.TokPipe && i+1 < len(tokens) && tokens[i+1].Kind == parser.TokPipe
}

func isDisallowedNegGuardOp(tokens []parser.Token, i int) bool {
	t := tokens[i]

	switch t.Kind {
	case parser.TokSemicolon, parser.TokQuestion, parser.TokComma:
		return true
	case parser.TokAmpersand:
		return i+1 < len(tokens) && tokens[i+1].Kind == parser.TokAmpersand
	case parser.TokIdent:
		return strings.EqualFold(t.Value, "and") || strings.EqualFold(t.Value, "xor") || strings.EqualFold(t.Value, "eqv") || strings.EqualFold(t.Value, "imp")
	default:
		return false
	}
}

func stripOuterParens(tokens []parser.Token, start, end int) (lo, hi int) {
	for start < end && tokens[start].Kind == parser.TokLParen {
		if producerGroupEnd(tokens, start, parser.TokLParen, parser.TokRParen) != end-1 {
			break
		}

		start++
		end--
	}

	return start, end
}

func negatedInstanceCheck(tokens []parser.Token, start, end int) (negatedInstanceMatch, bool) {
	start, end = stripOuterParens(tokens, start, end)
	if start >= end {
		return negatedInstanceMatch{}, false
	}

	t := tokens[start]
	if t.Kind == parser.TokBang || (t.Kind == parser.TokIdent && strings.EqualFold(t.Value, "not")) {
		innerStart, innerEnd := stripOuterParens(tokens, start+1, end)
		variable, comp, checkEnd := exactInstanceCheck(tokens, innerStart)

		if comp != "" && checkEnd == innerEnd {
			return negatedInstanceMatch{variable: variable, component: comp, checkEnd: checkEnd}, true
		}

		return negatedInstanceMatch{}, false
	}

	variable, comp, checkEnd := exactInstanceCheck(tokens, start)
	if comp == "" || checkEnd >= end {
		return negatedInstanceMatch{}, false
	}

	if isEqualsFalse(tokens[checkEnd:end]) {
		return negatedInstanceMatch{variable: variable, component: comp, checkEnd: checkEnd}, true
	}

	return negatedInstanceMatch{}, false
}

func isEqualsFalse(tail []parser.Token) bool {
	if len(tail) == 3 && tail[0].Kind == parser.TokEquals && tail[1].Kind == parser.TokEquals && tail[2].Kind == parser.TokIdent && strings.EqualFold(tail[2].Value, "false") {
		return true
	}

	if len(tail) == 2 && tail[0].Kind == parser.TokIdent && (strings.EqualFold(tail[0].Value, "eq") || strings.EqualFold(tail[0].Value, "is")) && tail[1].Kind == parser.TokIdent && strings.EqualFold(tail[1].Value, "false") {
		return true
	}

	return false
}

// isUnbracedBody reports whether the statement at tokens[i] is the whole body
// of an if or a loop written without braces, so may not run at all.
func isUnbracedBody(tokens []parser.Token, i int) bool {
	if i == 0 {
		return false
	}

	if isAnyWord(tokens[i-1], "do") {
		return true
	}

	if tokens[i-1].Kind != parser.TokRParen {
		return false
	}

	open := matchingOpenBackward(tokens, i-1, parser.TokLParen, parser.TokRParen)

	return open > 0 && isAnyWord(tokens[open-1], "if", "for", "while")
}

func negativeScriptGuardSpan(tokens []parser.Token, thenStart int, unbraced bool) (from, to int) {
	thenEnd, exits := scriptThenOutcome(tokens, thenStart)
	if thenEnd < 0 || thenEnd >= len(tokens) {
		return 0, 0
	}

	if exits {
		// The code after it runs whether or not the check did.
		if unbraced {
			return 0, 0
		}

		return tokens[thenEnd].Offset, enclosingScriptBlockEnd(tokens, thenEnd)
	}

	if thenEnd+1 < len(tokens) && tokens[thenEnd].Kind == parser.TokIdent && strings.EqualFold(tokens[thenEnd].Value, "else") && tokens[thenEnd+1].Kind == parser.TokLBrace {
		rbrace := producerGroupEnd(tokens, thenEnd+1, parser.TokLBrace, parser.TokRBrace)
		if rbrace > thenEnd+1 {
			return tokens[thenEnd+1].Offset + 1, tokens[rbrace].Offset
		}
	}

	return 0, 0
}

func scriptThenOutcome(tokens []parser.Token, thenStart int) (int, bool) {
	if thenStart >= len(tokens) {
		return -1, false
	}

	if tokens[thenStart].Kind == parser.TokLBrace {
		rbrace := producerGroupEnd(tokens, thenStart, parser.TokLBrace, parser.TokRBrace)
		if rbrace < 0 {
			return -1, false
		}

		return rbrace + 1, scriptBlockExits(tokens[thenStart+1 : rbrace])
	}

	if isScriptExitKeyword(tokens, thenStart) {
		if stmtEnd := scriptExitStmtEnd(tokens, thenStart); stmtEnd > thenStart {
			return stmtEnd, true
		}
	}

	return -1, false
}

func isScriptExitKeyword(tokens []parser.Token, i int) bool {
	if i >= len(tokens) || tokens[i].Kind != parser.TokIdent {
		return false
	}

	if i+1 < len(tokens) && (tokens[i+1].Kind == parser.TokDot || tokens[i+1].Kind == parser.TokEquals) {
		return false
	}

	switch strings.ToLower(tokens[i].Value) {
	case "return", "throw", "abort", "rethrow", "continue", "break":
		return true
	default:
		return false
	}
}

func scriptExitStmtEnd(tokens []parser.Token, start int) int {
	kw := tokens[start]
	j := start + 1

	switch strings.ToLower(kw.Value) {
	case "rethrow":
		if j < len(tokens) && tokens[j].Kind == parser.TokSemicolon {
			return j + 1
		}

		return j
	case "continue", "break":
		if j < len(tokens) && tokens[j].Line == kw.Line && tokens[j].Kind == parser.TokIdent {
			j++
		}

		if j < len(tokens) && tokens[j].Kind == parser.TokSemicolon {
			return j + 1
		}

		return j
	}

	if j < len(tokens) && tokens[j].Kind == parser.TokSemicolon {
		return j + 1
	}

	if j < len(tokens) && (tokens[j].Kind == parser.TokRBrace || tokens[j].Line > kw.Line) {
		return j
	}

	depth := 0

	for j < len(tokens) {
		t := tokens[j]
		if depth == 0 {
			if t.Kind == parser.TokSemicolon {
				return j + 1
			}

			if t.Kind == parser.TokRBrace {
				return j
			}

			if j > start+1 && t.Line > tokens[j-1].Line && canEndScriptExpr(tokens[j-1].Kind) {
				return j
			}
		}

		switch t.Kind {
		case parser.TokLParen, parser.TokLBracket, parser.TokLBrace:
			depth++
		case parser.TokRParen, parser.TokRBracket, parser.TokRBrace:
			depth--
			if depth < 0 {
				return -1
			}
		default:
		}

		j++
	}

	return j
}

func canEndScriptExpr(k parser.TokenKind) bool {
	switch k {
	case parser.TokIdent, parser.TokNumber, parser.TokString, parser.TokRParen, parser.TokRBracket, parser.TokRBrace:
		return true
	default:
		return false
	}
}

// scriptBlockExits reports whether a braced block unconditionally transfers
// control out at its own top level (not nested inside an if/loop/try branch).
func scriptBlockExits(body []parser.Token) bool {
	for i := 0; i < len(body); {
		t := body[i]
		if t.Kind == parser.TokSemicolon {
			i++

			continue
		}

		if isScriptExitKeyword(body, i) {
			return true
		}

		next := skipScriptStmt(body, i)
		if next <= i {
			return false
		}

		i = next
	}

	return false
}

func skipScriptStmt(tokens []parser.Token, start int) int {
	t := tokens[start]
	if t.Kind == parser.TokLBrace {
		rbrace := producerGroupEnd(tokens, start, parser.TokLBrace, parser.TokRBrace)
		if rbrace < 0 {
			return -1
		}

		return rbrace + 1
	}

	if t.Kind == parser.TokIdent {
		switch strings.ToLower(t.Value) {
		case "if", "for", "while", "catch", "switch":
			return skipParenControlStmt(tokens, start+1)
		case "else", "try", "finally", "do":
			return skipControlBody(tokens, start+1)
		}
	}

	return skipSimpleStmt(tokens, start)
}

func skipParenControlStmt(tokens []parser.Token, pos int) int {
	if pos >= len(tokens) || tokens[pos].Kind != parser.TokLParen {
		return -1
	}

	rparen := producerGroupEnd(tokens, pos, parser.TokLParen, parser.TokRParen)
	if rparen < 0 {
		return -1
	}

	return skipControlBody(tokens, rparen+1)
}

// skipControlBody skips the statement an if, a loop or an else runs. Without
// braces that is one statement, itself perhaps an if or a loop: an exit in it
// is not one the block always takes.
func skipControlBody(tokens []parser.Token, pos int) int {
	for pos < len(tokens) {
		if tokens[pos].Kind == parser.TokLBrace {
			rbrace := producerGroupEnd(tokens, pos, parser.TokLBrace, parser.TokRBrace)
			if rbrace < 0 {
				return -1
			}

			return rbrace + 1
		}

		switch {
		case isAnyWord(tokens[pos], "if", "for", "while", "switch") && pos+1 < len(tokens) && tokens[pos+1].Kind == parser.TokLParen:
			rparen := producerGroupEnd(tokens, pos+1, parser.TokLParen, parser.TokRParen)
			if rparen < 0 {
				return -1
			}

			pos = rparen + 1
		case isAnyWord(tokens[pos], "try", "do"):
			pos++
		default:
			return skipSimpleStmt(tokens, pos)
		}
	}

	return -1
}

func skipSimpleStmt(tokens []parser.Token, start int) int {
	depth := 0

	for i := start; i < len(tokens); i++ {
		t := tokens[i]
		if depth == 0 {
			if t.Kind == parser.TokSemicolon {
				return i + 1
			}

			if i > start && t.Line > tokens[i-1].Line && canEndScriptExpr(tokens[i-1].Kind) {
				return i
			}
		}

		switch t.Kind {
		case parser.TokLParen, parser.TokLBracket, parser.TokLBrace:
			depth++
		case parser.TokRParen, parser.TokRBracket, parser.TokRBrace:
			depth--
			if depth < 0 {
				return -1
			}
		default:
		}
	}

	return len(tokens)
}

func enclosingScriptBlockEnd(tokens []parser.Token, start int) int {
	depth := 0

	for i := start; i < len(tokens); i++ {
		t := tokens[i]
		switch t.Kind {
		case parser.TokLBrace:
			depth++
		case parser.TokRBrace:
			if depth == 0 {
				return t.Offset
			}

			depth--
		case parser.TokIdent:
			if depth == 0 && (i == 0 || tokens[i-1].Kind != parser.TokDot) && (strings.EqualFold(t.Value, "case") || strings.EqualFold(t.Value, "default")) {
				return t.Offset
			}
		default:
		}
	}

	return math.MaxInt
}

func negativeTagGuardSpan(tokens []parser.Token, bodyStart int) (from, to int) {
	cfifDepth, nestedDepth := 1, 0
	seenElse, hasElse, hasElseIf, exits := false, false, false, false
	elseBodyStart, closeLT, closeEnd := -1, -1, -1

	for i := bodyStart; i+1 < len(tokens); i++ {
		if tokens[i].Kind != parser.TokLT {
			continue
		}

		closing, nameIdx, ok := parseTagHead(tokens, i)
		if !ok {
			continue
		}

		gt := findTagGT(tokens, nameIdx)
		if gt < 0 {
			break
		}

		tagName := strings.ToLower(tokens[nameIdx].Value)

		if tagName == "cfif" {
			if closing {
				cfifDepth--
				if cfifDepth == 0 {
					closeLT = i
					closeEnd = gt + 1

					break
				}
			} else {
				cfifDepth++
			}
		} else if cfifDepth == 1 {
			switch {
			case !closing && tagName == "cfelse" && nestedDepth == 0:
				seenElse = true
				hasElse = true
				elseBodyStart = gt + 1
			case !closing && tagName == "cfelseif" && nestedDepth == 0:
				seenElse = true
				hasElseIf = true
			case isTagBlockContainer(tagName):
				if closing {
					nestedDepth = max(0, nestedDepth-1)
				} else if !isSelfClosingTag(tokens, gt) {
					nestedDepth++
				}
			case !closing && !seenElse && nestedDepth == 0 && isTagExitName(tagName):
				exits = true
			}
		}

		i = gt
	}

	if closeLT < 0 {
		return 0, 0
	}

	if exits && !hasElse && !hasElseIf {
		if closeEnd >= len(tokens) {
			return 0, 0
		}

		return tokens[closeEnd].Offset, enclosingTagBlockEnd(tokens, closeEnd)
	}

	if !exits && hasElse && !hasElseIf && elseBodyStart >= 0 && elseBodyStart < closeLT {
		return tokens[elseBodyStart].Offset, tokens[closeLT].Offset
	}

	return 0, 0
}

func enclosingTagBlockEnd(tokens []parser.Token, start int) int {
	depth := 0

	for i := start; i+1 < len(tokens); i++ {
		if tokens[i].Kind != parser.TokLT {
			continue
		}

		closing, nameIdx, ok := parseTagHead(tokens, i)
		if !ok {
			continue
		}

		gt := findTagGT(tokens, nameIdx)
		if gt < 0 {
			break
		}

		tagName := strings.ToLower(tokens[nameIdx].Value)

		if !closing && depth == 0 && isTagSiblingBoundary(tagName) {
			return tokens[i].Offset
		}

		if tagName == "cfif" || isTagBlockContainer(tagName) || tagName == "cfcomponent" {
			if closing {
				if depth == 0 {
					return tokens[i].Offset
				}

				depth--
			} else if !isSelfClosingTag(tokens, gt) {
				depth++
			}
		}

		i = gt
	}

	return math.MaxInt
}

func parseTagHead(tokens []parser.Token, lt int) (closing bool, nameIdx int, ok bool) {
	next := lt + 1
	if next >= len(tokens) {
		return false, 0, false
	}

	if tokens[next].Kind == parser.TokSlash {
		closing = true
		next++
	}

	if next >= len(tokens) || tokens[next].Kind != parser.TokIdent {
		return false, 0, false
	}

	return closing, next, true
}

func findTagGT(tokens []parser.Token, from int) int {
	for i := from; i < len(tokens); i++ {
		if tokens[i].Kind == parser.TokGT {
			return i
		}
	}

	return -1
}

func isSelfClosingTag(tokens []parser.Token, gt int) bool {
	return gt > 0 && tokens[gt-1].Kind == parser.TokSlash
}

func isTagBlockContainer(name string) bool {
	switch name {
	case "cfloop", "cftry", "cfswitch", "cfscript", "cffunction", "cfcatch", "cfcase", "cfdefaultcase":
		return true
	default:
		return false
	}
}

func isTagSiblingBoundary(name string) bool {
	switch name {
	case "cfelse", "cfelseif", "cfcatch", "cfcase", "cfdefaultcase":
		return true
	default:
		return false
	}
}

func isTagExitName(name string) bool {
	switch name {
	case "cfreturn", "cfthrow", "cfabort", "cfrethrow", "cfcontinue", "cfbreak":
		return true
	default:
		return false
	}
}
