package resolve

import (
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
)

// A factory can install callbacks on a single instance before returning
// it. Follow the immediate local use without changing the class contract.
func (r *Resolver) returnedMethod(call *parser.CallSite, pr *parser.ParseResult, dir string) *parser.FunctionDef {
	if pr == nil || !call.HasSpan || len(call.Chain) != 0 || !isIdent(call.Variable) || int(call.StartByte) > len(pr.Content) || call.Caller == "" {
		return nil
	}

	at, ok := receiverWrittenBefore(pr.Content, int(call.StartByte), call.Variable)
	if !ok {
		return nil
	}

	writes := between(pr.Assignments(), max(0, at-2048), at)
	for i := len(writes) - 1; i >= 0; i-- {
		w := &writes[i]
		if !strings.EqualFold(w.Target, call.Variable) {
			continue
		}

		if !w.Local || w.Op != parser.AssignSet || w.Value[1] > at {
			return nil
		}

		gap := allTokens(pr.Content[w.Value[1]:at])
		if len(gap) > 0 && gap[0].Value == ";" {
			gap = gap[1:]
		}

		if len(gap) != 0 && (len(gap) != 2 || gap[0].Kind != parser.TokIdent || gap[1].Value != "(") {
			return nil
		}

		recv, calls, ok := callChain(w.ValueText(pr.Content))
		if !ok || len(calls) != 1 || recv != "" && !strings.EqualFold(recv, "this") {
			return nil
		}

		if recv == "" && r.builtinCallShadowed(calls[0].name, call.Line, call.Caller, pr) {
			return nil
		}

		start, ok := lineOffset(pr.Content, max(0, pr.FuncScopeAt(w.Line).Start))
		if !ok || start > w.Statement || !callbackStatement(pr.Content[start:w.Statement]) {
			return nil
		}

		fd := r.bareFunc(calls[0].name, pr, dir, call.Caller)

		return r.returnedMemberDef(fd, call.FuncName)
	}

	return nil
}

func (r *Resolver) returnedMemberDef(fd *parser.FunctionDef, name string) *parser.FunctionDef {
	if fd == nil || !fd.URI.IsFile() || fd.Generated {
		return nil
	}

	method := r.producerFor(fd)
	if method == nil || len(method.body) < 2 {
		return nil
	}

	nodes := method.body
	last := &nodes[len(nodes)-1]

	nodes = nodes[:len(nodes)-1]
	if last.kind != "return" || producerHasReturns(nodes) {
		return nil
	}

	root := normalizeProducerPath(producerPath(producerTokens(last.expression)))
	if !isIdent(root) {
		return nil
	}

	for i := len(nodes) - 1; i >= 0; i-- {
		n := &nodes[i]

		obj, field, ok := strings.Cut(normalizeProducerPath(n.target), ".")
		if n.kind != "set" || !ok || obj != root || !isIdent(field) {
			return nil
		}

		ref := producerPath(producerTokens(n.expression))

		scope, member, ok := strings.Cut(ref, ".")
		if !ok || !strings.EqualFold(scope, "variables") || !isIdent(member) {
			return nil
		}

		if !strings.EqualFold(field, name) {
			continue
		}

		file := fileuri.Path(fd.URI)

		source := r.sourceInfo(file)
		if len(writesTo(source.assignments(), member, writeRule{scopes: []string{"variables"}, compound: true})) > 0 {
			return nil
		}

		return r.funcInFile(file, member)
	}

	return nil
}
