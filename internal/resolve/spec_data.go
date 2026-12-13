package resolve

import (
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// TestBox passes spec.data to the body of it(). Resolve values where the
// spec is registered, outside the callback's parameter scope.
func (r *Resolver) boundSpecData(pr *parser.ParseResult, c *parser.CallSite, dir string) string {
	if !c.HasSpan || len(c.Chain) != 0 || !strings.EqualFold(pr.Extends, "testbox.system.BaseSpec") {
		return ""
	}

	parts := strings.Split(strings.ToLower(c.Variable), ".")
	if len(parts) != 3 || parts[0] != "arguments" || hasWrittenFunc(pr, "it") {
		return ""
	}

	cl, pos := r.closureParameter(pr, int(c.StartByte), parts[1])
	if cl == nil || pos != 0 || !callbackParameterStable(pr.Content, cl.from, int(c.StartByte), parts[1]) || !guardPathStable(pr.Content, cl.from, int(c.StartByte), c.Variable) {
		return ""
	}

	provider := pr.InnermostCallAround(cl.functionFrom, cl.to)
	if provider == nil || provider.Variable != "" || len(provider.Chain) != 0 || !strings.EqualFold(provider.FuncName, "it") || !provider.HasSpan || provider.StartByte >= provider.EndByte || uint64(provider.EndByte) > uint64(len(pr.Content)) {
		return ""
	}

	scope := pr.FuncScopeAt(int(provider.Line))
	if pr.FuncDeclares(max(0, scope.Start), scope.End, "it") || argumentOf(pr, provider.Caller, "it") != nil {
		return ""
	}

	ts := allTokens(pr.Content[provider.StartByte:provider.EndByte])
	if len(ts) < 4 || ts[1].Kind != parser.TokLParen {
		return ""
	}

	args := producerSplit(ts[2 : len(ts)-1])
	if callbackParameterName(args, int(provider.StartByte), cl.functionFrom, []string{"title", "body"}) != "body" {
		return ""
	}

	field := specDataField(args, parts[2])
	if field == "" {
		return ""
	}

	comp, _ := r.receiverComponentD(field, provider.Line, provider.Caller, c.FuncName, pr, dir, nil, lookupCtx{call: provider, depth: 1})
	if comp == "" || comp == "$any" || r.ResolveFunc(comp, c.FuncName, dir) == nil {
		return ""
	}

	return comp
}

func specDataField(args [][]parser.Token, key string) string {
	var data []parser.Token

	for _, arg := range args {
		if callbackNamedArgument(arg) && strings.EqualFold(arg[0].Value, "data") {
			if data != nil {
				return ""
			}

			data = arg[2:]
		}
	}

	if len(data) < 5 || data[0].Kind != parser.TokLBrace || producerGroupEnd(data, 0, parser.TokLBrace, parser.TokRBrace) != len(data)-1 {
		return ""
	}

	value := ""

	for _, field := range producerSplit(data[1 : len(data)-1]) {
		if !callbackNamedArgument(field) {
			return ""
		}

		if strings.EqualFold(field[0].Value, key) {
			if value != "" || len(field) != 3 || field[2].Kind != parser.TokIdent {
				return ""
			}

			value = field[2].Value
		}
	}

	return value
}
