package resolve

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
)

func rawSSE(call *parser.CallSite, pr *parser.ParseResult) bool {
	if !strings.EqualFold(call.FuncName, "sse") || call.Variable != "" || hasWrittenFunc(pr, "sse") {
		return false
	}

	path := strings.ToLower(filepath.ToSlash(fileuri.Path(pr.URI)))

	return strings.HasSuffix(path, "/coldbox/system/web/routing/router.cfc") || strings.HasSuffix(path, "/coldbox/system/web/context/ssestreamer.cfc")
}

func firstStreamCallback(provider *parser.CallSite, closure *closureSpan, pr *parser.ParseResult) bool {
	if !provider.HasSpan || uint64(provider.EndByte) > uint64(len(pr.Content)) || provider.StartByte >= provider.EndByte {
		return false
	}

	ts := allTokens(pr.Content[provider.StartByte:provider.EndByte])

	return len(ts) >= 3 && ts[1].Kind == parser.TokLParen && callbackParameterName(producerSplit(ts[2:len(ts)-1]), int(provider.StartByte), closure.functionFrom, []string{"callback"}) == "callback"
}

func (r *Resolver) externalReceiver(call *parser.CallSite, pr *parser.ParseResult) string {
	switch strings.ToLower(call.Variable) {
	case "variables.$playwright", "variables.$browser", "variables.$context", "arguments.dialog":
		if kind := r.wheelsPlaywright(call, pr); kind != "" {
			return kind
		}
	}

	switch strings.ToLower(call.FuncName) {
	case "html", "attr", "select":
		if jsoupElement(call, pr) {
			return "org.jsoup.nodes.Element"
		}
	case "send", "comment", "isclosed", "close", "getconnectionid":
		if strings.EqualFold(call.Variable, "variables.emitter") && strings.HasSuffix(strings.ToLower(filepath.ToSlash(fileuri.Path(pr.URI))), "/coldbox/system/web/context/sseemitter.cfc") {
			writes := writesTo(pr.Assignments(), "emitter", writeRule{scopes: []string{"variables"}, compound: true})
			if len(writes) == 1 && strings.EqualFold(writes[0].ValueText(pr.Content), "arguments.emitter") && strings.EqualFold(pr.FuncScopeAt(writes[0].Line).Name, "init") {
				return "ortus.boxlang.web.util.SSEEmitter"
			}
		}

		if call.HasSpan {
			closure, param := r.closureParameter(pr, int(call.StartByte), strings.ToLower(call.Variable))
			if param == 0 && closure != nil {
				provider := pr.InnermostCallAround(closure.functionFrom, closure.to)
				if provider != nil && rawSSE(provider, pr) && firstStreamCallback(provider, closure, pr) && callbackParameterStable(pr.Content, closure.from, int(call.StartByte), strings.ToLower(call.Variable)) {
					return "ortus.boxlang.web.util.SSEEmitter"
				}
			}
		}
	}

	return ""
}

func jsoupElement(call *parser.CallSite, pr *parser.ParseResult) bool {
	name, index, ok := strings.Cut(call.Variable, "[")
	if !ok || !strings.HasSuffix(index, "]") || strings.ContainsAny(index[:len(index)-1], "[]") {
		return false
	}

	scope, ok := enclosingScope(pr, call.Line)
	if !ok {
		return false
	}

	before := int(call.Line)
	for step := range 3 {
		a, _, found := lastAssignmentTo(pr.Assignments(), pr.Content, name, scope.Start, before)
		if !found {
			return false
		}

		ts := allTokens(a.ValueText(pr.Content))
		if step == 2 {
			if len(ts) != 3 || ts[1].Kind != parser.TokLParen || ts[2].Kind != parser.TokRParen {
				return false
			}

			return jsoupLoader(ts[0].Value, pr)
		}

		if len(ts) < 5 || ts[1].Kind != parser.TokDot || ts[3].Kind != parser.TokLParen || producerGroupEnd(ts, 3, parser.TokLParen, parser.TokRParen) != len(ts)-1 {
			return false
		}

		method := strings.ToLower(ts[2].Value)
		if step == 0 && method != "select" && method != "getelementsbytag" && method != "getelementsbyattributevalue" || step == 1 && method != "parse" {
			return false
		}

		name = ts[0].Value
		before = a.Line
	}

	return false
}

func jsoupLoader(method string, pr *parser.ParseResult) bool {
	scope, ok := funcScope(pr, method)
	if !ok {
		return false
	}

	start, ok := lineOffset(pr.Content, scope.Start)
	if !ok {
		return false
	}

	end, ok := lineOffset(pr.Content, scope.End+1)
	if !ok {
		end = len(pr.Content)
	}

	body := wheelsTokens(pr.Content[start:end])

	if strings.Count(body, wheelsTokens("<cfreturn")) != 1 {
		return false
	}

	assignments := onLines(pr.Assignments(), scope.Start, scope.End)
	for i := range assignments {
		a := &assignments[i]
		if a.Target != "" && strings.Contains(body, wheelsTokens("<cfset "+a.Target+` = createObject("java","org.jsoup.Jsoup")><cfreturn `+a.Target+">")) {
			return true
		}
	}

	return false
}

// RequestContext wraps the raw BoxLang emitter before invoking the callback.
// A TestBox factory can erase its return type via prepareMock.
func (r *Resolver) streamContext(provider *parser.CallSite, component string, pr *parser.ParseResult, baseDir string) bool {
	path := r.ComponentPath("coldbox.system.web.context.RequestContext", baseDir)
	if path == "" || r.ComponentPath("coldbox.system.web.context.SSEEmitter", baseDir) == "" || !strings.Contains(r.sourceMethods(path)["sse"].body, wheelsTokens("new coldbox.system.web.context.SSEEmitter(")) {
		return false
	}

	if component != "$any" {
		return strings.EqualFold(path, r.ComponentPath(component, baseDir))
	}

	scope, ok := enclosingScope(pr, provider.Line)
	if !ok {
		return false
	}

	a, _, ok := lastAssignmentTo(pr.Assignments(), pr.Content, provider.Variable, scope.Start, int(provider.Line))
	if !ok {
		return false
	}

	ts := allTokens(a.ValueText(pr.Content))
	if len(ts) != 3 || ts[1].Kind != parser.TokLParen || ts[2].Kind != parser.TokRParen {
		return false
	}

	body := r.sourceMethods(fileuri.Path(pr.URI))[strings.ToLower(ts[0].Value)].body

	// Ignore returns inside setup callbacks. Require one top-level return
	// and an unchanged local holding the prepared RequestContext.
	tokens := strings.Split(strings.TrimSuffix(body, "\t"), "\t")
	if len(tokens) < 3 || tokens[len(tokens)-3] != "return" || tokens[len(tokens)-1] != ";" {
		return false
	}

	name := tokens[len(tokens)-2]
	if name == "" {
		return false
	}

	depth := 0

	for _, token := range tokens[:len(tokens)-3] {
		switch token {
		case "{":
			depth++
		case "}":
			depth--
		case "return":
			if depth == 0 {
				return false
			}
		}
	}

	return depth == 0 && strings.Contains(body, wheelsTokens("var "+name+" = prepareMock(new coldbox.system.web.context.RequestContext(")) && strings.Count("\t"+body, "\t"+name+"\t=\t") == 1
}
