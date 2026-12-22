package resolve

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/docs"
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

// reduceInitialComponent extracts the component of the initial-value argument
// passed to `.reduce( cb, init )` (initIndex=1) or `arrayReduce( col, cb, init )`
// (initIndex=2), supporting both positional and `initialValue = ...` named forms.
func (r *Resolver) reduceInitialComponent(args string, initIndex int, line uint32, beforeByte int, caller string, pr *parser.ParseResult, baseDir string, depth int) string {
	pieces := producerSplit(producerTokens(args))

	return r.reduceInitialFromPieces(pieces, initIndex, line, beforeByte, caller, pr, baseDir, depth)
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
// passes through a `.reduce(...)` / `.reduceRight(...)` hop with a concrete
// initial value.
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
		if reduced := r.reduceHopInitialComponent(call, hopIdx, pr, baseDir); reduced != "" {
			ret = reduced
		}
	}

	tr.addf("native chain hop %q on %q returns %q", hop, comp, ret)

	return ret, "", false
}

// reduceChainComponent resolves a chained call on an untyped or native receiver
// that passes through a `.reduce(...)` / `.reduceRight(...)` hop with a concrete
// initial-value component, e.g. `list.reduce( fn, new Other() ).ok()`.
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

	comp := r.reduceInitialComponent(c.args, 1, call.Line, int(call.StartByte), call.Caller, pr, baseDir, 0)
	if comp == "" {
		return "", -1
	}

	tr.addf("chain hop %q establishes %q from its initial value", c.name, comp)

	return comp, reduceIdx
}

// reduceHopInitialComponent refines a native `$builtin.*` `.reduce(...)` hop
// inside walkHops from `"$any"` to the initial value's concrete component.
func (r *Resolver) reduceHopInitialComponent(call *parser.CallSite, hopIdx int, pr *parser.ParseResult, baseDir string) string {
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

	return r.reduceInitialComponent(calls[hopIdx].args, 1, call.Line, int(call.StartByte), call.Caller, pr, baseDir, 0)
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
		return r.reduceInitialComponent(last.args, 2, line, beforeByte, caller, pr, baseDir, depth)
	}

	if isReduceMethod(last.name) && (recv != "" || len(calls) > 1) {
		prefix := collectionExpression(recv, calls[:len(calls)-1])
		if r.isCustomCollectionMethod(prefix, last.name, int(line), caller, pr, baseDir, "", depth) {
			return ""
		}

		return r.reduceInitialComponent(last.args, 1, line, beforeByte, caller, pr, baseDir, depth)
	}

	return ""
}
