package resolve

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
)

// static.f() uses the component's static scope. Check the nearest
// declaration before considering its modifiers so an instance override
// cannot expose a static method further up the inheritance chain.
func (r *Resolver) staticScopeMethod(pr *parser.ParseResult, call *parser.CallSite) *parser.FunctionDef {
	if r.Index == nil || pr == nil || !pr.URI.IsFile() || r.builtinCallShadowed("static", call.Line, call.Caller, pr) || pr.HasScopedAssignment(parser.ScopeVariables, "static") {
		return nil
	}

	file := fileuri.Path(pr.URI)
	if !strings.EqualFold(filepath.Ext(file), ".cfc") {
		return nil
	}

	def := r.lookupFunc(file, call.FuncName, 0)
	if def == nil || def.Generated || !def.URI.IsFile() {
		return nil
	}

	owner := fileuri.Path(def.URI)
	if !strings.EqualFold(filepath.Ext(owner), ".cfc") {
		return nil
	}

	content := pr.Content

	inherited := !samePath(owner, file)
	if inherited {
		content = r.sourceInfo(owner).content
	}

	spans := r.functionSpansIn(owner, content)
	for i := range spans {
		span := &spans[i]
		if span.Kind != parser.FunctionDeclared || !strings.EqualFold(span.Name, def.Name) || span.Line != int(def.Line) || span.Start < 0 || span.Params <= span.Start || span.Params > len(content) {
			continue
		}

		if inherited && span.Access != "" && !strings.EqualFold(span.Access, "public") {
			return nil
		}

		for _, t := range allTokens(content[span.Start:span.Params]) {
			if strings.EqualFold(t.Value, "function") {
				break
			}

			if strings.EqualFold(t.Value, "static") {
				return def
			}
		}

		return nil
	}

	return nil
}
