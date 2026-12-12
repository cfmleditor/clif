package resolve

import (
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
)

// Wheels resources forwards its named callback to resource, which invokes
// it with the mapper. Check the loaded methods and each fluent hop before
// using that contract. A standalone resources.cfc is not the bound mapper.
func (r *Resolver) mapperCallback(p *parser.CallSite, closure *closureSpan, pr *parser.ParseResult, dir string, ctx lookupCtx) string {
	if !strings.EqualFold(p.FuncName, "resources") || len(p.Chain) > 8 || p.Variable == "" {
		return ""
	}

	ts := allTokens(pr.Content[p.StartByte:p.EndByte])
	if len(ts) < 3 || ts[1].Kind != parser.TokLParen || callbackParameterName(producerSplit(ts[2:len(ts)-1]), int(p.StartByte), closure.functionFrom, nil) != "callback" {
		return ""
	}

	fd, comp := r.callbackProviderFunc(p, pr, dir, ctx)
	if fd == nil {
		return ""
	}

	mapper := r.ComponentPath("wheels.Mapper", dir)
	if mapper == "" || !samePath(r.ComponentPath(comp, dir), mapper) {
		return ""
	}

	for _, hop := range p.Chain {
		step := r.ResolveFunc(comp, parser.CallHopName(hop), dir)
		if step == nil || !samePath(step.ReturnComponent, mapper) {
			return ""
		}
	}

	body := r.sourceMethods(fileuri.Path(fd.URI))["resources"].body
	if body != wheelsTokens(`return resource(argumentCollection=arguments,$plural=true,$call="resources");`) {
		return ""
	}

	target := r.ResolveFunc(comp, "resource", dir)
	if target == nil {
		return ""
	}

	resource := r.sourceMethods(fileuri.Path(target.URI))["resource"].body
	guard := wheelsTokens(`IsCustomFunction(arguments.callback)`)
	resource = strings.ReplaceAll(resource, guard, "")

	invoke := wheelsTokens("arguments.callback(this);")
	if !strings.Contains(resource, invoke) || strings.Contains(strings.Replace(resource, invoke, "", 1), wheelsTokens("callback")) {
		return ""
	}

	return comp
}
