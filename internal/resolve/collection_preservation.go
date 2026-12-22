package resolve

import (
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/nativetype"
	"github.com/cfmleditor/clif/internal/parser"
)

// Preservation follows the complete expression, never a regex prefix. The
// source must already have a collection element contract. Map, erased returns,
// properties, and unrecognized operations do not preserve that contract.
func (r *Resolver) collectionExpressionElementAt(receiver string, calls []chainCall, header, start, beforeByte int, caller string, pr *parser.ParseResult, baseDir string, depth int, leaf string) string {
	last := calls[len(calls)-1]
	if strings.EqualFold(last.name, "valueArray") && strings.TrimSpace(last.args) == "" {
		return r.structCollectionValue(collectionExpression(receiver, calls[:len(calls)-1]), header, start, caller, pr, baseDir, depth+1, leaf)
	}

	if strings.EqualFold(last.name, "keyArray") && strings.TrimSpace(last.args) == "" && r.collectionExpressionComponent(receiver, calls[:len(calls)-1], header, caller, pr, baseDir, leaf) == nativetype.Type("struct") {
		return nativetype.Type("string")
	}

	if preservesArrayElements(last.name) && (receiver != "" || len(calls) > 1) {
		return r.elementOfAt(collectionExpression(receiver, calls[:len(calls)-1]), header, start, beforeByte, caller, pr, baseDir, depth+1, leaf)
	}

	if strings.EqualFold(last.name, "map") && (receiver != "" || len(calls) > 1) {
		prefix := collectionExpression(receiver, calls[:len(calls)-1])
		if !r.isCustomCollectionMethod(prefix, "map", header, caller, pr, baseDir, leaf, depth) {
			if r.isKnownStructReceiver(prefix, header, caller, pr, baseDir, leaf, depth) {
				return ""
			}

			return r.mapCallbackElement(last.args, 0, header, caller, pr, baseDir, depth)
		}
	}

	// A chain the receiver runs — receiver.hop1().hop2() — walks its earlier
	// hops' returns to what the last call runs on, as the check's own walk
	// does. Each hop's return must be a proven component: an erased one
	// leaves the element unprovable.
	if receiver != "" && len(calls) > 1 {
		comp := r.collectionReceiver(receiver, header, caller, last.name, pr, baseDir, leaf, depth)

		lookup := r.FuncLookup(baseDir)

		for _, c := range calls[:len(calls)-1] {
			if comp == "" || strings.HasPrefix(comp, "$") && !strings.HasPrefix(comp, "$builtin.") {
				return ""
			}

			comp = hopReturns(lookup, comp, c, false)
		}

		if comp == "" || strings.HasPrefix(comp, "$") && !strings.HasPrefix(comp, "$builtin.") {
			return ""
		}

		return r.methodElement(comp, last.name, last.args, baseDir, depth)
	}

	if len(calls) != 1 {
		return ""
	}

	self := fileuri.Path(pr.URI)
	if receiver == "" && !pr.Declares(last.name) && r.ResolveFunc(self, last.name, baseDir) == nil {
		if elem, handled := r.globalCollectionElement(last, header, start, beforeByte, caller, pr, baseDir, depth, leaf); handled {
			return elem
		}
	}

	target := self
	if receiver != "" && !strings.EqualFold(receiver, "this") && !strings.EqualFold(receiver, "variables") {
		target = r.collectionReceiver(receiver, header, caller, last.name, pr, baseDir, leaf, depth)

		// A receiver the call itself is accepted on as dynamic hands back a
		// dynamic collection: ContentBox's 1.0.4 patch loops over
		// `pageService.getAll()` from `pageService@cb`, a namespace the current
		// modules no longer declare, and its loop variable was reported as
		// untyped where every call on pageService was accepted.
		if target == "$any" || r.uninstalledModule(target) {
			return "$any"
		}
	}

	// The receiver is the variable of a loop around the read — the admin's
	// pages chain off the item a registry container's collection loop binds:
	//
	//	<cfloop collection="#drivers#" index="driverClass" item="driver">
	//		<cfloop array="#driver.getCustomFields()#" index="field">
	//
	// The item holds what the collection's elements are, the way a direct
	// assignment of one would.
	if receiver != "" && (target == "" || target == self) {
		if comp := r.loopElementD(&parser.CallSite{Variable: receiver, Line: conv.Uint32(header)}, pr, baseDir, nil, depth+1); comp != "" {
			return r.methodElement(comp, last.name, last.args, baseDir, depth)
		}
	}

	return r.methodElement(target, last.name, last.args, baseDir, depth)
}

func (r *Resolver) globalCollectionElement(last chainCall, header, start, beforeByte int, caller string, pr *parser.ParseResult, baseDir string, depth int, leaf string) (string, bool) {
	switch strings.ToLower(last.name) {
	case "structvaluearray":
		pieces := producerSplit(producerTokens(last.args))
		if len(pieces) == 1 {
			return r.structCollectionValue(producerText(pieces[0]), header, start, caller, pr, baseDir, depth+1, leaf), true
		}
	case "structkeyarray":
		if strings.TrimSpace(last.args) != "" && len(producerSplit(producerTokens(last.args))) == 1 {
			return nativetype.Type("string"), true
		}
	case "entityload":
		return r.loadedEntityElement(last.args, baseDir), true
	case "ormexecutequery":
		return r.queriedEntityElement(last.args, baseDir), true
	case "arraymap":
		return r.mapCallbackElement(last.args, 1, header, caller, pr, baseDir, depth), true
	default:
		if globalPreservesArrayElements(last.name) {
			pieces := producerSplit(producerTokens(last.args))
			if len(pieces) > 0 {
				return r.elementOfAt(producerText(pieces[0]), header, start, beforeByte, caller, pr, baseDir, depth+1, leaf), true
			}
		}
	}

	return "", false
}

func (r *Resolver) structCollectionValue(expression string, header, start int, caller string, pr *parser.ParseResult, baseDir string, depth int, leaf string) string {
	if depth > maxElementHops || expression == "" {
		return ""
	}

	if match := loopPath(expression); match != nil && (match[1] == "" || strings.EqualFold(match[1], "local")) {
		if rhs, assigned, ok := r.localAssignmentAt(pr, match[2], start, header); ok {
			if !collectionLocalUntouched(pr.Content, match[2], assigned, header) {
				return ""
			}

			return r.structCollectionValue(rhs, header, start, caller, pr, baseDir, depth+1, leaf)
		}
	}

	receiver, calls, ok := callChain(expression)
	if !ok {
		return ""
	}

	last := calls[len(calls)-1]
	if preservesStructValues(last.name) && (receiver != "" || len(calls) > 1) {
		return r.structCollectionValue(collectionExpression(receiver, calls[:len(calls)-1]), header, start, caller, pr, baseDir, depth+1, leaf)
	}

	if strings.EqualFold(last.name, "map") && (receiver != "" || len(calls) > 1) {
		prefix := collectionExpression(receiver, calls[:len(calls)-1])
		if r.isKnownStructReceiver(prefix, header, caller, pr, baseDir, leaf, depth) {
			return r.mapCallbackElement(last.args, 0, header, caller, pr, baseDir, depth)
		}
	}

	if receiver == "" && len(calls) == 1 && !pr.Declares(last.name) && r.ResolveFunc(fileuri.Path(pr.URI), last.name, baseDir) == nil {
		if strings.EqualFold(last.name, "structMap") {
			return r.mapCallbackElement(last.args, 1, header, caller, pr, baseDir, depth)
		}

		if globalPreservesStructValues(last.name) {
			pieces := producerSplit(producerTokens(last.args))
			if len(pieces) > 0 {
				return r.structCollectionValue(producerText(pieces[0]), header, start, caller, pr, baseDir, depth+1, leaf)
			}
		}
	}

	comp := r.collectionExpressionComponent(receiver, calls[:len(calls)-1], header, caller, pr, baseDir, leaf)

	fd := r.ResolveFunc(comp, last.name, baseDir)
	if fd == nil || fd.CollectionValues == nil {
		return ""
	}

	budget := 128

	return r.collectionSourcesOf(fd, fd.CollectionValues.Sources, 0, &budget)
}

// Withhold value contracts after any intervening use of a local container.
// This conservative boundary includes aliases, escapes and element writes;
// earlier read-only uses can be admitted when their lifetime is modeled.
func collectionLocalUntouched(content, name string, assigned, header int) bool {
	for line := range strings.Lines(sourceText(content, assigned+1, header)) {
		for _, token := range producerTokens(line) {
			if token.Kind == parser.TokString && len(parser.InterpolatedExpressions(token.Value)) > 0 {
				return false
			}

			if token.Kind == parser.TokIdent && strings.EqualFold(token.Value, name) {
				return false
			}
		}
	}

	at, ok := lineOffset(content, header)
	if !ok {
		return false
	}

	headerLine, _, _ := strings.Cut(content[at:], "\n")

	tokens := producerTokens(headerLine)
	for i, token := range tokens {
		if token.Kind == parser.TokString && len(parser.InterpolatedExpressions(token.Value)) > 0 {
			return false
		}

		if token.Kind != parser.TokIdent || !strings.EqualFold(token.Value, name) {
			continue
		}

		if i+3 < len(tokens) && tokens[i+1].Kind == parser.TokDot && tokens[i+3].Kind == parser.TokLParen {
			switch strings.ToLower(tokens[i+2].Value) {
			case "each", "filter", "map", "some", "every", "valuearray":
				continue
			}
		}

		if i >= 2 && tokens[i-1].Kind == parser.TokLParen && (collectionBuiltin(tokens[i-2].Value) == "struct" || strings.EqualFold(tokens[i-2].Value, "structValueArray")) {
			continue
		}

		return false
	}

	return true
}

// Resolve the complete producer before applying a native element contract.
// In particular a speculative family, a custom method with the same spelling,
// and a failed intermediate call cannot establish the native operation.
func (r *Resolver) collectionExpressionComponent(receiver string, calls []chainCall, header int, caller string, pr *parser.ParseResult, baseDir, leaf string) string {
	key := SpeculativeReceiver{File: fileuri.Path(pr.URI), Caller: caller, Variable: strings.ToLower(receiver)}
	if r.SpeculativeReceivers[key] != "" {
		return ""
	}

	call := &parser.CallSite{Variable: receiver, Caller: caller, Line: conv.Uint32(header), FuncName: "keyArray"}

	comp := fileuri.Path(pr.URI)
	if receiver != "" {
		comp, _ = r.receiverComponentD(receiver, call.Line, caller, call.FuncName, pr, baseDir, nil, lookupCtx{leaf: leaf, call: call})
		if comp == "" || comp == "$any" {
			switch strings.ToLower(receiver) {
			case "request", "application", "session", "server", "url", "form", "cgi", "cookie", "client", "local", "arguments", "variables":
				comp = nativetype.Type("struct")
			}
		}
	} else if len(calls) > 0 && !pr.Declares(calls[0].name) && r.ResolveFunc(comp, calls[0].name, baseDir) == nil {
		comp = r.BuiltinReturnLookup(calls[0].name)
		calls = calls[1:]
	}

	if comp == "" {
		return ""
	}

	for _, hop := range calls {
		call.Chain = append(call.Chain, parser.CallHop(hop.name+"("+hop.args+")"))
	}

	comp, _, _, done := r.walkHops(comp, "", call, pr, baseDir, nil)
	if done {
		return ""
	}

	return comp
}

func preservesArrayElements(method string) bool {
	switch strings.ToLower(method) {
	case "filter", "slice", "reverse", "duplicate":
		return true
	}

	return false
}

func globalPreservesArrayElements(method string) bool {
	switch strings.ToLower(method) {
	case "arrayfilter", "arrayslice", "arrayreverse", "duplicate":
		return true
	}

	return false
}

func collectionExpression(receiver string, calls []chainCall) string {
	var expression strings.Builder
	expression.WriteString(receiver)

	for _, call := range calls {
		if expression.Len() > 0 {
			expression.WriteByte('.')
		}

		expression.WriteString(call.name)
		expression.WriteByte('(')
		expression.WriteString(call.args)
		expression.WriteByte(')')
	}

	return expression.String()
}

func callbackCollectionExpression(provider *parser.CallSite) string {
	calls := make([]chainCall, 0, len(provider.Chain))
	for _, hop := range provider.Chain {
		if _, property := parser.PropertyName(hop); property {
			return ""
		}

		if expression, ok := parser.CallExpression(hop); ok {
			_, parsed, valid := callChain(expression)
			if !valid || len(parsed) != 1 {
				return ""
			}

			calls = append(calls, parsed[0])
		} else {
			calls = append(calls, chainCall{name: parser.CallHopName(hop)})
		}
	}

	return collectionExpression(provider.Variable, calls)
}

// collectionReceiver is what the receiver of a collection expression holds,
// as a call on it would find it: its own lookup, then a componentResolver
// matching its name (Slatwall's $.slatwall), which canResolveCall tries next.
// A resolver that does not follow the call names nothing here.
func (r *Resolver) collectionReceiver(receiver string, header int, caller, method string, pr *parser.ParseResult, baseDir, leaf string, depth int) string {
	comp, _ := r.receiverComponentD(receiver, conv.Uint32(header), caller, method, pr, baseDir, nil, lookupCtx{leaf: leaf})
	if comp == "" && depth == 0 && len(r.InferArgsFiles) > 0 {
		comp, _ = r.receiverComponentD(receiver, conv.Uint32(header), caller, method, pr, baseDir, nil, lookupCtx{leaf: leaf, callers: true})
	}

	if comp != "" {
		return comp
	}

	comp, noFollow, _ := r.matchResolver(receiver, nil, nil)
	if noFollow {
		return ""
	}

	return comp
}
