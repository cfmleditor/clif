package resolve

import (
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// LocalFactoryField follows a local callback returning a literal struct.
// The result is evidence for confidence reports, since captured state and
// runtime mutations can change the value before use.
func (r *Resolver) LocalFactoryField(pr *parser.ParseResult, site *parser.CallSite, dir string) string {
	root, field, ok := strings.Cut(strings.ToLower(site.Variable), ".")
	if !ok || !site.HasSpan || site.Caller == "" || len(site.Chain) != 0 || !isIdent(root) || !isIdent(field) {
		return ""
	}

	write := factoryLocal(pr, site, root, int(site.StartByte))
	if write == nil {
		return ""
	}

	recv, calls, ok := callChain(write.ValueText(pr.Content))
	if !ok || recv != "" || len(calls) != 1 {
		return ""
	}

	factory := factoryLocal(pr, site, strings.ToLower(calls[0].name), write.At)
	if factory == nil || pr.OutsideDeclaringClosure(factory.At, write.At) || r.callbackParameterShadows(calls[0].name, nil, pr, site) || r.callbackParameterShadows(root, nil, pr, site) {
		return ""
	}

	name := factoryRecordClass(factory.ValueText(pr.Content), field)
	if name == "" {
		return ""
	}

	return r.ComponentPath(name, dir)
}

func factoryLocal(pr *parser.ParseResult, site *parser.CallSite, name string, before int) *parser.Assignment {
	scope := pr.FuncScopeAt(int(site.Line))

	var found *parser.Assignment

	writes := pr.Assignments()
	for i := range writes {
		w := &writes[i]
		if w.Line < scope.Start || w.Line > scope.End {
			continue
		}

		target := strings.TrimPrefix(strings.ToLower(w.Target), "local.")
		if target != name && !strings.HasPrefix(target, name+".") && !strings.HasPrefix(target, name+"[") {
			continue
		}

		if w.Local && pr.OutsideDeclaringClosure(w.At, int(site.StartByte)) {
			continue
		}

		if found != nil || !w.Local || target != name || w.Op != parser.AssignSet || w.Value[1] > before {
			return nil
		}

		found = w
	}

	return found
}

func factoryRecordClass(source, field string) string {
	if len(source) > 65536 {
		return ""
	}

	t := scriptTokens(source)
	if len(t) < 6 || len(t) > 4096 {
		return ""
	}

	fn := strings.EqualFold(t[0].Value, "function")
	if fn {
		t = t[1:]
	}

	if t[0].Kind != parser.TokLParen {
		return ""
	}

	end := parser.GroupEnd(t, 0, parser.TokLParen, parser.TokRParen)
	if end < 1 {
		return ""
	}

	t = t[end+1:]
	if !fn {
		if len(t) < 2 || t[0].Value != "=" || t[1].Value != ">" {
			return ""
		}

		t = t[2:]
	}

	if len(t) < 2 || t[0].Kind != parser.TokLBrace || parser.GroupEnd(t, 0, parser.TokLBrace, parser.TokRBrace) != len(t)-1 {
		return ""
	}

	nodes := scriptProducerMethod(nil, t[1:len(t)-1]).body
	if len(nodes) == 0 || nodes[len(nodes)-1].kind != "return" {
		return ""
	}

	value := factoryRecordField(producerTokens(nodes[len(nodes)-1].expression), field)
	if len(value) == 0 {
		return ""
	}

	for i := len(nodes) - 2; i >= 0; i-- {
		n := &nodes[i]
		if n.kind != "set" && n.kind != "effect" {
			return ""
		}

		if len(value) == 1 && value[0].Kind == parser.TokIdent && strings.EqualFold(normalizeProducerPath(n.target), value[0].Value) {
			if !strings.HasPrefix(n.target, "local.") {
				return ""
			}

			value = producerTokens(n.expression)
		}
	}

	return recordConstructor(value)
}

func recordConstructor(value []parser.Token) string {
	if len(value) < 4 || !strings.EqualFold(value[0].Value, "new") {
		return ""
	}

	for i := 2; i < len(value); i++ {
		if value[i].Kind == parser.TokLParen && parser.GroupEnd(value, i, parser.TokLParen, parser.TokRParen) == len(value)-1 {
			return producerPath(value[1:i])
		}
	}

	return ""
}

func factoryRecordField(t []parser.Token, field string) []parser.Token {
	if len(t) < 2 || t[0].Kind != parser.TokLBrace || parser.GroupEnd(t, 0, parser.TokLBrace, parser.TokRBrace) != len(t)-1 {
		return nil
	}

	var value []parser.Token

	for _, pair := range producerSplit(t[1 : len(t)-1]) {
		if len(pair) < 3 || pair[0].Kind != parser.TokIdent || pair[1].Value != ":" && pair[1].Value != "=" {
			return nil
		}

		if strings.EqualFold(pair[0].Value, field) {
			if value != nil {
				return nil
			}

			value = pair[2:]
		}
	}

	return value
}
