package resolve

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/docs"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/nativetype"
	"github.com/cfmleditor/clif/internal/parser"
)

func isReduceMethod(name string) bool {
	return strings.EqualFold(name, "reduce") || strings.EqualFold(name, "reduceRight")
}

func isGlobalReduceBuiltin(name string) bool {
	switch strings.ToLower(name) {
	case "arrayreduce", "arrayreduceright",
		"structreduce", "structreduceright",
		"listreduce", "listreduceright",
		"queryreduce", "queryreduceright",
		"stringreduce", "stringreduceright",
		"collectionreduce", "collectionreduceright":
		return true
	default:
		return false
	}
}

// isCustomComponentMethod reports whether any concrete alternative in comp
// declares method (or onMissingMethod).
func (r *Resolver) isCustomComponentMethod(comp, method, baseDir string) bool {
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

// reduceResult is what `.reduce( cb, init )` (initIndex=1) or
// `arrayReduce( col, cb, init )` (initIndex=2) returns: the initial value, for
// an empty collection, or what the callback returned last. It is both, sorted
// and joined with "|", and "" when either is unknown: the initial value alone
// reported a call only the callback's result has.
func (r *Resolver) reduceResult(args string, initIndex int, line uint32, beforeByte int, caller string, pr *parser.ParseResult, baseDir string, depth int) string {
	pieces := producerSplit(producerTokens(args))

	initial := r.reduceInitialFromPieces(pieces, initIndex, line, beforeByte, caller, pr, baseDir, depth)
	if initial == "" {
		return ""
	}

	returned := r.callbackReturns(reduceCallback(pieces, initIndex-1), int(line), caller, pr, baseDir, depth, func(params []string, body, expr []parser.Token) (string, bool) {
		return r.reduceStep(initial, params, body, expr, baseDir)
	})
	if returned == "" {
		return ""
	}

	return unionOf(initial, returned)
}

// reduceCallback is the callback among reduce's arguments, passed by name or
// at index.
func reduceCallback(pieces [][]parser.Token, index int) []parser.Token {
	for _, piece := range pieces {
		if len(piece) < 3 || piece[0].Kind != parser.TokIdent || piece[1].Kind != parser.TokEquals || piece[2].Kind == parser.TokGT {
			continue
		}

		switch strings.ToLower(piece[0].Value) {
		case "callback", "closure", "udf":
			return piece[2:]
		}
	}

	if index >= len(pieces) {
		return nil
	}

	return pieces[index]
}

// reduceStep types what a reduce callback returns from its own parameters, and
// reports whether expr reads any. The accumulator is the initial value, or what
// a chain of methods called on it returns. Anything else read from a parameter
// is unknown, as is the accumulator once the body assigns it.
func (r *Resolver) reduceStep(initial string, params []string, body, expr []parser.Token, baseDir string) (string, bool) {
	// `new Total( acc )` is a Total whatever it is given.
	if len(params) == 0 || len(expr) == 0 || strings.EqualFold(expr[0].Value, "new") || !readsAny(expr, params) {
		return "", false
	}

	acc := params[0]
	if !strings.EqualFold(expr[0].Value, acc) || assignsAny(body, acc) {
		return "", true
	}

	if len(expr) == 1 {
		return initial, true
	}

	receiver, calls, ok := callChain(strings.ReplaceAll(strings.ReplaceAll(producerText(expr), " . ", "."), " (", "("))
	if !ok || !strings.EqualFold(receiver, acc) {
		return "", true
	}

	comp := initial
	for _, c := range calls {
		comp = hopReturns(func(alt, method string) string {
			if fd := r.ResolveFunc(alt, method, baseDir); fd != nil {
				return r.ReturnComponentOf(fd)
			}

			return ""
		}, comp, c, false)
		if comp == "" {
			return "", true
		}
	}

	return comp, true
}

// readsAny reports whether tokens read a variable of one of names: a use that
// is not a member's name.
func readsAny(tokens []parser.Token, names []string) bool {
	for i, t := range tokens {
		if t.Kind != parser.TokIdent || i > 0 && tokens[i-1].Kind == parser.TokDot {
			continue
		}

		if lex.ContainsFold(names, t.Value) {
			return true
		}
	}

	return false
}

// assignsAny reports whether tokens hold `name =`.
func assignsAny(tokens []parser.Token, name string) bool {
	for i := range tokens {
		if tokens[i].Kind == parser.TokIdent && strings.EqualFold(tokens[i].Value, name) && isAssignedAt(tokens, i+1) {
			return true
		}
	}

	return false
}

// isAssignedAt reports whether tokens[i] is an assignment's `=`, plain or
// compound, and not a comparison's or an arrow's.
func isAssignedAt(tokens []parser.Token, i int) bool {
	if i < len(tokens) {
		switch tokens[i].Kind {
		case parser.TokPlus, parser.TokMinus, parser.TokStar, parser.TokSlash, parser.TokAmpersand:
			i++
		default:
		}
	}

	if i >= len(tokens) || tokens[i].Kind != parser.TokEquals {
		return false
	}

	return i+1 >= len(tokens) || tokens[i+1].Kind != parser.TokEquals && tokens[i+1].Kind != parser.TokGT
}

func (r *Resolver) reduceInitialFromPieces(pieces [][]parser.Token, initIndex int, line uint32, beforeByte int, caller string, pr *parser.ParseResult, baseDir string, depth int) string {
	expr := extractInitialValueExpr(pieces, initIndex)
	if len(expr) == 0 {
		return ""
	}

	ctx := lookupCtx{depth: depth + 1}
	if beforeByte > 0 {
		ctx.call = &parser.CallSite{
			Line:      line,
			Caller:    caller,
			StartByte: conv.Uint32(beforeByte),
			HasSpan:   true,
		}
	}

	comp := r.argumentExprComponent(expr, line, caller, pr, baseDir, ctx)
	if comp == "" || strings.HasPrefix(comp, "$") {
		return ""
	}

	return comp
}

func extractInitialValueExpr(pieces [][]parser.Token, initIndex int) []parser.Token {
	for _, piece := range pieces {
		if len(piece) >= 3 && piece[0].Kind == parser.TokIdent && strings.EqualFold(piece[0].Value, "initialValue") && piece[1].Kind == parser.TokEquals {
			return piece[2:]
		}
	}

	if initIndex >= len(pieces) || len(pieces[initIndex]) == 0 {
		return nil
	}

	piece := pieces[initIndex]
	// Reject an unrelated named argument (e.g. `parallel = true`) in the positional slot.
	if len(piece) >= 2 && piece[0].Kind == parser.TokIdent && piece[1].Kind == parser.TokEquals {
		return nil
	}

	return piece
}

// resolveReduceChain handles a chained call whose receiver was untyped but
// passes through a `.reduce(...)` / `.reduceRight(...)` hop whose result
// reduceResult knows.
func (r *Resolver) resolveReduceChain(call *parser.CallSite, pr *parser.ParseResult, baseDir string, tr *callTrace) (string, bool) {
	reduced, reduceIdx := r.reduceChainComponent(call, pr, baseDir, tr)
	if reduced == "" {
		return "", false
	}

	rest := *call
	rest.Chain = call.Chain[reduceIdx+1:]
	comp, softComp := reduced, ""

	if len(rest.Chain) > 0 {
		var (
			reason string
			done   bool
		)

		if comp, softComp, reason, done = r.walkHops(comp, softComp, &rest, pr, baseDir, tr); done {
			return reason, true
		}
	}

	return r.checkMethodOn(comp, softComp, &rest, pr, baseDir, tr), true
}

func (r *Resolver) builtinHopReturn(comp, hop string, hopIdx int, call *parser.CallSite, pr *parser.ParseResult, baseDir string, tr *callTrace) (next, reason string, done bool) {
	ret, ok := docs.LookupBuiltinMethodReturn(comp, hop)
	if !ok {
		return "", "method '" + hop + "' not found on builtin " + comp[9:] + " (chain to '" + call.FuncName + "')", true
	}

	if ret == "$any" && isReduceMethod(hop) {
		if reduced := r.reduceHopResult(call, hopIdx, pr, baseDir); reduced != "" {
			ret = reduced
		}
	}

	if ret == "$any" && isEndMethod(hop) && comp == nativetype.Type("array") {
		if element := r.endHopElement(call, hopIdx, pr, baseDir); element != "" {
			ret = element
		}
	}

	tr.addf("native chain hop %q on %q returns %q", hop, comp, ret)

	return ret, "", false
}

// reduceChainComponent resolves a chained call on an untyped or native receiver
// that passes through a `.reduce(...)` / `.reduceRight(...)` hop whose result
// reduceResult knows, e.g. `list.reduce( fn, new Other() ).ok()`.
// Returns the component reached at the reduce hop and the index of that hop in
// call.Chain, or ("", -1) when none applies.
func (r *Resolver) reduceChainComponent(call *parser.CallSite, pr *parser.ParseResult, baseDir string, tr *callTrace) (string, int) {
	if pr == nil || !call.HasSpan || len(call.Chain) == 0 || int(call.StartByte) > len(pr.Content) {
		return "", -1
	}

	reduceIdx := -1

	for i, hop := range slices.Backward(call.Chain) {
		if isReduceMethod(parser.CallHopName(hop)) {
			reduceIdx = i

			break
		}
	}

	if reduceIdx < 0 {
		return "", -1
	}

	expr := receiverExprBeforeDot(r.owner().fileTokens(pr), pr.Content, int(call.StartByte))
	if expr == "" {
		return "", -1
	}

	recv, calls, ok := collectionCallChain(expr)
	if !ok || len(calls) != len(call.Chain) {
		return "", -1
	}

	c := calls[reduceIdx]
	if !isReduceMethod(c.name) {
		return "", -1
	}

	prefix := collectionExpression(recv, calls[:reduceIdx])
	if r.isCustomCollectionMethod(prefix, c.name, int(call.Line), call.Caller, pr, baseDir, "", 0) {
		return "", -1
	}

	comp := r.reduceResult(c.args, 1, call.Line, int(call.StartByte), call.Caller, pr, baseDir, 0)
	if comp == "" {
		return "", -1
	}

	tr.addf("chain hop %q returns %q: its initial value or what its callback returns", c.name, comp)

	return comp, reduceIdx
}

// reduceHopResult refines a native `$builtin.*` `.reduce(...)` hop inside
// walkHops from `"$any"` to reduceResult's answer.
func (r *Resolver) reduceHopResult(call *parser.CallSite, hopIdx int, pr *parser.ParseResult, baseDir string) string {
	if pr == nil || !call.HasSpan || int(call.StartByte) > len(pr.Content) {
		return ""
	}

	expr := receiverExprBeforeDot(r.owner().fileTokens(pr), pr.Content, int(call.StartByte))
	if expr == "" {
		return ""
	}

	_, calls, ok := collectionCallChain(expr)
	if !ok || hopIdx < 0 || hopIdx >= len(calls) || !isReduceMethod(calls[hopIdx].name) {
		return ""
	}

	return r.reduceResult(calls[hopIdx].args, 1, call.Line, int(call.StartByte), call.Caller, pr, baseDir, 0)
}

// isEndMethod reports whether an array's method gives one of its elements.
func isEndMethod(name string) bool {
	switch strings.ToLower(name) {
	case "first", "last", "pop", "shift":
		return true
	default:
		return false
	}
}

// endHopElement is the element of the array that call's hop, a first() or a
// last(), is made on.
func (r *Resolver) endHopElement(call *parser.CallSite, hopIdx int, pr *parser.ParseResult, baseDir string) string {
	if pr == nil || !call.HasSpan || int(call.StartByte) > len(pr.Content) {
		return ""
	}

	recv, calls, ok := collectionCallChain(receiverExprBeforeDot(r.owner().fileTokens(pr), pr.Content, int(call.StartByte)))
	if !ok || hopIdx < 0 || hopIdx >= len(calls) || !isEndMethod(calls[hopIdx].name) {
		return ""
	}

	return r.endElement(collectionExpression(recv, calls[:hopIdx]), call.Line, int(call.StartByte), call.Caller, pr, baseDir, 0)
}

// endElement is the element of the array collection is, read at a byte of line.
func (r *Resolver) endElement(collection string, line uint32, beforeByte int, caller string, pr *parser.ParseResult, baseDir string, depth int) string {
	start := 0
	if scope, ok := enclosingScope(pr, line); ok {
		start = scope.Start
	}

	comp := r.elementOfAt(collection, int(line), start, beforeByte, caller, pr, baseDir, depth+1, "")
	if strings.HasPrefix(comp, "$") {
		return ""
	}

	return comp
}

// reduceExprComponent resolves a standalone reduce expression such as
// `[ 1 ].reduce( fn, new Other() )` or `arrayReduce( list, fn, new Other() )`.
func (r *Resolver) reduceExprComponent(expr string, line uint32, beforeByte int, caller string, pr *parser.ParseResult, baseDir string, depth int) string {
	recv, calls, ok := collectionCallChain(expr)
	if !ok || len(calls) == 0 {
		return ""
	}

	last := calls[len(calls)-1]
	if recv == "" && len(calls) == 1 && isGlobalReduceBuiltin(last.name) && r.bareFunc(last.name, pr, baseDir, caller) == nil {
		return r.reduceResult(last.args, 2, line, beforeByte, caller, pr, baseDir, depth)
	}

	if isReduceMethod(last.name) && (recv != "" || len(calls) > 1) {
		prefix := collectionExpression(recv, calls[:len(calls)-1])
		if r.isCustomCollectionMethod(prefix, last.name, int(line), caller, pr, baseDir, "", depth) {
			return ""
		}

		return r.reduceResult(last.args, 1, line, beforeByte, caller, pr, baseDir, depth)
	}

	return ""
}
