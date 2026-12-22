package resolve

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/nativetype"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
)

// subscriptTarget splits a trailing bracket subscript (`expr[ index ]`) into
// its non-empty target expression (`expr`). Bare array literals (`[ 1, 2 ]`)
// have an empty prefix and return ("", false).
func subscriptTarget(expression string) (string, bool) {
	s := strings.TrimSpace(expression)
	if !strings.HasSuffix(s, "]") {
		return "", false
	}

	tokens := producerTokens(s)
	if len(tokens) < 3 || tokens[len(tokens)-1].Kind != parser.TokRBracket {
		return "", false
	}

	open := matchingOpenBackward(tokens, len(tokens)-1, parser.TokLBracket, parser.TokRBracket)
	if open <= 0 {
		return "", false
	}

	target := strings.TrimSpace(s[:tokens[open].Offset])
	if target == "" {
		return "", false
	}

	return target, true
}

// isCustomCollectionMethod reports whether receiver resolves to a concrete
// user component that declares method (or onMissingMethod), in which case
// native collection map/reduce inference must not override it.
func (r *Resolver) isCustomCollectionMethod(receiver, method string, header int, caller string, pr *parser.ParseResult, baseDir, leaf string, depth int) bool {
	if receiver == "" || strings.HasPrefix(receiver, "[") {
		return false
	}

	comp := r.collectionReceiver(receiver, header, caller, method, pr, baseDir, leaf, depth)
	if comp == "" || strings.HasPrefix(comp, "$") {
		return false
	}

	for alt := range strings.SplitSeq(comp, "|") {
		if r.ResolveFunc(alt, method, baseDir) != nil || r.ResolveFunc(alt, "onMissingMethod", baseDir) != nil {
			return true
		}
	}

	return false
}

// isKnownStructReceiver reports whether receiver is statically typed as a
// native struct (whose `.map()` returns a struct, not an array).
func (r *Resolver) isKnownStructReceiver(receiver string, header int, caller string, pr *parser.ParseResult, baseDir, leaf string, depth int) bool {
	if receiver == "" || strings.HasPrefix(receiver, "[") {
		return false
	}

	return r.collectionReceiver(receiver, header, caller, "map", pr, baseDir, leaf, depth) == nativetype.Type("struct")
}

// mapCallbackElement infers the component returned by the callback argument of
// `.map( cb )` or `arrayMap( arr, cb )`. Supports inline closures, braced and
// expression arrow functions, and same-file/extends named function references.
// Returns "" when any return path is unknown, primitive, or missing.
func (r *Resolver) mapCallbackElement(args string, callbackIndex int, header int, caller string, pr *parser.ParseResult, baseDir string, depth int) string {
	pieces := producerSplit(producerTokens(args))
	if callbackIndex >= len(pieces) || len(pieces[callbackIndex]) == 0 {
		return ""
	}

	cb := producerUnwrap(pieces[callbackIndex])
	if len(cb) == 0 {
		return ""
	}

	// Arrow function: `( params ) => body` or `param => body`.
	if arrow := findTopLevelArrow(cb); arrow >= 0 {
		body := cb[arrow+2:]
		if len(body) == 0 {
			return ""
		}

		if body[0].Kind == parser.TokLBrace {
			closeBrace := producerGroupEnd(body, 0, parser.TokLBrace, parser.TokRBrace)
			if closeBrace != len(body)-1 {
				return ""
			}

			return r.closureBodyReturnComponent(body[1:closeBrace], header, caller, pr, baseDir, depth)
		}

		comp := r.argumentExprComponent(body, conv.Uint32(header), caller, pr, baseDir, lookupCtx{depth: depth + 1})
		if comp == "" || strings.HasPrefix(comp, "$") {
			return ""
		}

		return comp
	}

	// Inline function literal: `[returnType] function [name]( params ) { body }`.
	if body, ok := inlineFunctionBody(cb); ok {
		return r.closureBodyReturnComponent(body, header, caller, pr, baseDir, depth)
	}

	// Named function reference: `list.map( makeOther )` or `list.map( this.makeOther )`.
	return r.namedCallbackReturnComponent(cb, caller, pr, baseDir)
}

func findTopLevelArrow(tokens []parser.Token) int {
	depth := 0

	for i := 0; i+1 < len(tokens); i++ {
		switch tokens[i].Kind {
		case parser.TokLParen, parser.TokLBracket, parser.TokLBrace:
			depth++
		case parser.TokRParen, parser.TokRBracket, parser.TokRBrace:
			depth--
			if depth < 0 {
				return -1
			}
		case parser.TokEquals:
			if depth == 0 && tokens[i+1].Kind == parser.TokGT {
				return i
			}
		default:
		}
	}

	return -1
}

func inlineFunctionBody(tokens []parser.Token) ([]parser.Token, bool) {
	fnIdx := -1
	if len(tokens) >= 4 && tokens[0].Kind == parser.TokIdent && strings.EqualFold(tokens[0].Value, "function") {
		fnIdx = 0
	} else if len(tokens) >= 5 && tokens[0].Kind == parser.TokIdent && tokens[1].Kind == parser.TokIdent && strings.EqualFold(tokens[1].Value, "function") {
		fnIdx = 1
	}

	if fnIdx < 0 {
		return nil, false
	}

	pos := fnIdx + 1
	if pos < len(tokens) && tokens[pos].Kind == parser.TokIdent {
		pos++ // optional function expression name
	}

	if pos >= len(tokens) || tokens[pos].Kind != parser.TokLParen {
		return nil, false
	}

	rparen := producerGroupEnd(tokens, pos, parser.TokLParen, parser.TokRParen)
	if rparen < 0 || rparen+1 >= len(tokens) || tokens[rparen+1].Kind != parser.TokLBrace {
		return nil, false
	}

	rbrace := producerGroupEnd(tokens, rparen+1, parser.TokLBrace, parser.TokRBrace)
	if rbrace != len(tokens)-1 {
		return nil, false
	}

	return tokens[rparen+2 : rbrace], true
}

// closureBodyReturnComponent collects every top-level return inside a closure
// body (skipping nested closure bodies) and verifies that all paths return a
// concrete component and control cannot fall off the end without returning.
func (r *Resolver) closureBodyReturnComponent(body []parser.Token, header int, caller string, pr *parser.ParseResult, baseDir string, depth int) string {
	if !scriptBlockExits(body) && !endsWithExitingIfElse(body) {
		return ""
	}

	var elements []string

	foundReturn := false

	for i := 0; i < len(body); i++ {
		if body[i].Kind == parser.TokLBrace && closureBody(body, i) {
			if e := matchingBrace(body, i); e > 0 {
				i = e
			}

			continue
		}

		if body[i].Kind != parser.TokIdent || !strings.EqualFold(body[i].Value, "return") {
			continue
		}

		if i > 0 && body[i-1].Kind == parser.TokDot {
			continue
		}

		expr := returnExpr(body, i+1, len(body))
		if len(expr) == 0 {
			return ""
		}

		retLine := conv.Uint32(header + max(0, int(body[i].Line)-1))
		comp := r.argumentExprComponent(expr, retLine, caller, pr, baseDir, lookupCtx{depth: depth + 1})

		if comp == "" || strings.HasPrefix(comp, "$") {
			return ""
		}

		foundReturn = true

		for alt := range strings.SplitSeq(comp, "|") {
			if !slices.ContainsFunc(elements, func(held string) bool { return cfpath.SamePath(held, alt) }) {
				elements = append(elements, alt)
			}
		}
	}

	if !foundReturn {
		return ""
	}

	slices.Sort(elements)

	return strings.Join(elements, "|")
}

// endsWithExitingIfElse reports whether body ends in `if (...) { ... } else { ... }`
// where both branches unconditionally exit.
func endsWithExitingIfElse(body []parser.Token) bool {
	lastStmt := -1

	for i := 0; i < len(body); {
		if body[i].Kind == parser.TokSemicolon {
			i++

			continue
		}

		lastStmt = i
		next := skipScriptStmt(body, i)

		if next <= i {
			return false
		}

		// Attach trailing `else ...` to the `if` statement.
		if body[i].Kind == parser.TokIdent && strings.EqualFold(body[i].Value, "if") && next < len(body) && body[next].Kind == parser.TokIdent && strings.EqualFold(body[next].Value, "else") {
			elseNext := skipScriptStmt(body, next)
			if elseNext <= next {
				return false
			}

			next = elseNext
		}

		i = next
	}

	if lastStmt < 0 || body[lastStmt].Kind != parser.TokIdent || !strings.EqualFold(body[lastStmt].Value, "if") {
		return false
	}

	pos := lastStmt + 1
	if pos >= len(body) || body[pos].Kind != parser.TokLParen {
		return false
	}

	rparen := producerGroupEnd(body, pos, parser.TokLParen, parser.TokRParen)
	if rparen < 0 {
		return false
	}

	thenEnd, thenExits := scriptThenOutcome(body, rparen+1)
	if !thenExits || thenEnd >= len(body) || body[thenEnd].Kind != parser.TokIdent || !strings.EqualFold(body[thenEnd].Value, "else") {
		return false
	}

	_, elseExits := scriptThenOutcome(body, thenEnd+1)

	return elseExits
}

func (r *Resolver) namedCallbackReturnComponent(cb []parser.Token, caller string, pr *parser.ParseResult, baseDir string) string {
	name := ""

	switch len(cb) {
	case 1:
		if cb[0].Kind == parser.TokIdent {
			name = cb[0].Value
		}
	case 3:
		if cb[0].Kind == parser.TokIdent && (strings.EqualFold(cb[0].Value, "this") || strings.EqualFold(cb[0].Value, "variables")) && cb[1].Kind == parser.TokDot && cb[2].Kind == parser.TokIdent {
			name = cb[2].Value
		}
	}

	if name == "" {
		return ""
	}

	def := r.bareFunc(name, pr, baseDir, caller)
	if def == nil {
		return ""
	}

	ret := r.ReturnComponentOf(def)
	if ret == "" || strings.HasPrefix(ret, "$") {
		return ""
	}

	return ret
}

// literalCallReceiverComponent refines a literal-receiver call (parsed with
// Component="$any", Variable="") when the source before `.method` is a
// subscripted collection whose element component is known — e.g.
// `[ 1 ].map( function( n ){ return new Other(); } )[ 1 ].ok()` or
// `[ new Other() ][ 1 ].ok()`.
func (r *Resolver) literalCallReceiverComponent(call *parser.CallSite, pr *parser.ParseResult, baseDir string, tr *callTrace) string {
	if pr == nil || !call.HasSpan || int(call.StartByte) > len(pr.Content) {
		return ""
	}

	expr := receiverExprBeforeDot(r.owner().fileTokens(pr), pr.Content, int(call.StartByte))
	if expr == "" {
		return ""
	}

	start := 0
	if scope, ok := enclosingScope(pr, call.Line); ok {
		start = scope.Start
	}

	if target, ok := subscriptTarget(expr); ok {
		if comp := r.elementOfAt(target, int(call.Line), start, int(call.StartByte), call.Caller, pr, baseDir, 0, ""); comp != "" && !strings.HasPrefix(comp, "$") {
			tr.addf("refined literal subscript receiver %q to %q", expr, comp)

			return comp
		}
	}

	if comp := r.reduceExprComponent(expr, call.Line, int(call.StartByte), call.Caller, pr, baseDir, 0); comp != "" {
		tr.addf("refined literal reduce receiver %q to %q", expr, comp)

		return comp
	}

	return ""
}
