package resolve

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/lex"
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
	if callbackIndex >= len(pieces) {
		return ""
	}

	return r.callbackReturns(pieces[callbackIndex], header, caller, pr, baseDir, depth, nil)
}

// stepTyper types an expression a callback returns from the callback's own
// parameters, and reports whether it is the one to answer for expr.
type stepTyper func(params []string, body, expr []parser.Token) (string, bool)

// callbackReturns is the component every path of the callback returns, or "".
// own, when not nil, is asked for each returned expression first.
func (r *Resolver) callbackReturns(callback []parser.Token, header int, caller string, pr *parser.ParseResult, baseDir string, depth int, own stepTyper) string {
	cb := producerUnwrap(callback)
	if len(cb) == 0 {
		return ""
	}

	typed := func(params []string, body, expr []parser.Token, line int) string {
		if own != nil {
			if comp, ok := own(params, body, producerUnwrap(expr)); ok {
				return comp
			}
		}

		if !closureReadsKnown(params, body, expr, func(value []parser.Token, at int) string {
			return r.argumentExprComponent(value, conv.Uint32(header+max(0, at-1)), caller, pr, baseDir, lookupCtx{depth: depth + 1})
		}) {
			return ""
		}

		comp := r.argumentExprComponent(expr, conv.Uint32(line), caller, pr, baseDir, lookupCtx{depth: depth + 1})
		if strings.HasPrefix(comp, "$") {
			return ""
		}

		return comp
	}

	// Arrow function: `( params ) => body` or `param => body`.
	if arrow := findTopLevelArrow(cb); arrow >= 0 {
		body, params := cb[arrow+2:], paramNames(producerUnwrap(cb[:arrow]))
		if len(body) == 0 {
			return ""
		}

		if body[0].Kind != parser.TokLBrace {
			return typed(params, body, body, header)
		}

		closeBrace := producerGroupEnd(body, 0, parser.TokLBrace, parser.TokRBrace)
		if closeBrace != len(body)-1 {
			return ""
		}

		body = body[1:closeBrace]

		return closureBodyReturns(body, header, func(expr []parser.Token, line int) string { return typed(params, body, expr, line) })
	}

	// Inline function literal: `[returnType] function [name]( params ) { body }`.
	if params, body, ok := inlineFunction(cb); ok {
		return closureBodyReturns(body, header, func(expr []parser.Token, line int) string { return typed(params, body, expr, line) })
	}

	// Named function reference: `list.map( makeOther )` or `list.map( this.makeOther )`.
	return r.namedCallbackReturnComponent(cb, caller, pr, baseDir)
}

// closureReadsKnown reports whether what expr, returned by a callback, reads
// can be typed by the code around the callback. Its own parameters cannot, and
// neither can a variable its body gives a value typed calls unknown: the
// enclosing function may have another variable of the same name.
func closureReadsKnown(params []string, body, expr []parser.Token, typed func(value []parser.Token, line int) string) bool {
	return closureValueKnown(params, body, expr, typed, map[string]bool{})
}

// closureValueKnown reads each variable once: seen holds those read or being
// read, and one that is not known ends the search.
func closureValueKnown(params []string, body, expr []parser.Token, typed func(value []parser.Token, line int) string, seen map[string]bool) bool {
	expr = producerUnwrap(expr)
	if len(expr) == 0 {
		return false
	}

	// `new Total( x )` is a Total whatever x is.
	if strings.EqualFold(expr[0].Value, "new") {
		return true
	}

	for i, t := range expr {
		// The value is what its first name leads to, or, in `a ? b : c` and
		// `a ?: b`, what any does.
		if i > 0 && !slices.ContainsFunc(expr, func(t parser.Token) bool { return t.Kind == parser.TokQuestion }) {
			break
		}

		if t.Kind != parser.TokIdent || i > 0 && tokensDot(expr, i-1) {
			continue
		}

		name := strings.ToLower(t.Value)
		if name == "arguments" || lex.ContainsFold(params, name) {
			return false
		}

		at := i
		if name == "local" && i+2 < len(expr) && tokensDot(expr, i+1) {
			at = i + 2
			name = strings.ToLower(expr[at].Value)
		}

		// `held[ 1 ]` is an element of what the body gave held.
		if at+1 < len(expr) && expr[at+1].Kind == parser.TokLBracket || seen[name] {
			continue
		}

		seen[name] = true

		if !closureWritesKnown(params, body, name, typed, seen) {
			return false
		}
	}

	return true
}

func tokensDot(tokens []parser.Token, i int) bool {
	return i < len(tokens) && tokens[i].Kind == parser.TokDot
}

// closureWritesKnown reports whether every value body gives name is known.
func closureWritesKnown(params []string, body []parser.Token, name string, typed func(value []parser.Token, line int) string, seen map[string]bool) bool {
	for i, t := range body {
		if t.Kind != parser.TokIdent || !strings.EqualFold(t.Value, name) || i > 0 && tokensDot(body, i-1) && (i < 2 || !strings.EqualFold(body[i-2].Value, "local")) {
			continue
		}

		if !isAssignedAt(body, i+1) {
			// `var x;` and `for ( var x in found )` give it no value read here.
			if i > 0 && isAnyWord(body[i-1], "var") {
				return false
			}

			continue
		}

		end := skipSimpleStmt(body, i)
		if body[i+1].Kind != parser.TokEquals || end <= i+2 {
			return false
		}

		value := body[i+2 : end]
		if value[len(value)-1].Kind == parser.TokSemicolon {
			value = value[:len(value)-1]
		}

		if !closureValueKnown(params, body, value, typed, seen) || typed(value, int(t.Line)) == "" {
			return false
		}
	}

	return true
}

// unionOf is every component a and b name, each once, sorted and joined.
func unionOf(a, b string) string {
	var all []string

	for alt := range strings.SplitSeq(a+"|"+b, "|") {
		if alt != "" && !slices.ContainsFunc(all, func(held string) bool { return cfpath.SamePath(held, alt) }) {
			all = append(all, alt)
		}
	}

	slices.Sort(all)

	return strings.Join(all, "|")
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

// inlineFunction is a function literal's parameter names and body.
func inlineFunction(tokens []parser.Token) (params []string, body []parser.Token, ok bool) {
	fnIdx := -1
	if len(tokens) >= 4 && tokens[0].Kind == parser.TokIdent && strings.EqualFold(tokens[0].Value, "function") {
		fnIdx = 0
	} else if len(tokens) >= 5 && tokens[0].Kind == parser.TokIdent && tokens[1].Kind == parser.TokIdent && strings.EqualFold(tokens[1].Value, "function") {
		fnIdx = 1
	}

	if fnIdx < 0 {
		return nil, nil, false
	}

	pos := fnIdx + 1
	if pos < len(tokens) && tokens[pos].Kind == parser.TokIdent {
		pos++ // optional function expression name
	}

	if pos >= len(tokens) || tokens[pos].Kind != parser.TokLParen {
		return nil, nil, false
	}

	rparen := producerGroupEnd(tokens, pos, parser.TokLParen, parser.TokRParen)
	if rparen < 0 || rparen+1 >= len(tokens) || tokens[rparen+1].Kind != parser.TokLBrace {
		return nil, nil, false
	}

	rbrace := producerGroupEnd(tokens, rparen+1, parser.TokLBrace, parser.TokRBrace)
	if rbrace != len(tokens)-1 {
		return nil, nil, false
	}

	return paramNames(tokens[pos+1 : rparen]), tokens[rparen+2 : rbrace], true
}

// closureBodyReturns collects every top-level return inside a closure
// body (skipping nested closure bodies) and verifies that all paths return a
// concrete component and control cannot fall off the end without returning.
func closureBodyReturns(body []parser.Token, header int, typed func(expr []parser.Token, line int) string) string {
	if !scriptBlockExits(body) && !endsWithExitingIfElse(body) {
		return ""
	}

	union := ""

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

		comp := typed(expr, header+max(0, int(body[i].Line)-1))
		if comp == "" {
			return ""
		}

		union = unionOf(union, comp)
	}

	return union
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
