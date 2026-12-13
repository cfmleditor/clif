package unresolved

import (
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// Adobe query objects expose metadata through an engine-specific API.
// Require an explicit query argument and both zero-argument calls.
func (a *annotator) queryLabels(site *parser.CallSite) *Inference {
	if !strings.EqualFold(site.FuncName, "getColumnLabels") || len(site.Chain) != 1 || site.Caller == "" || site.StartByte >= site.EndByte || uint64(site.EndByte) > uint64(len(a.pr.Content)) {
		return nil
	}

	hop, ok := parser.CallExpression(site.Chain[0])
	if !ok || evidenceTokens(hop) != evidenceTokens("getMeta()") || evidenceTokens(a.pr.Content[site.StartByte:site.EndByte]) != evidenceTokens("getColumnLabels()") {
		return nil
	}

	name := strings.TrimPrefix(strings.ToLower(site.Variable), "arguments.")

	scope := a.pr.FuncScopeAt(int(site.Line))
	if !strings.EqualFold(scope.Name, site.Caller) {
		return nil
	}

	writes := a.pr.Assignments()
	for i := range writes {
		w := &writes[i]
		if w.Line < scope.Start || w.Line > int(site.Line) {
			continue
		}

		switch strings.ToLower(w.Target) {
		case name, "arguments." + name, "local." + name:
			return nil
		}
	}

	for i := range a.pr.Funcs {
		f := &a.pr.Funcs[i]
		if !strings.EqualFold(f.Name, site.Caller) {
			continue
		}

		for j := range f.Arguments {
			arg := &f.Arguments[j]
			if strings.EqualFold(arg.Name, name) && strings.EqualFold(arg.Type, "query") {
				return inferred(ConfidenceMedium, "adobe-query-metadata", "Adobe ColdFusion query.getMeta().getColumnLabels()", site.Variable+" is declared as a query argument", "Engine-specific metadata API, runtime support unverified")
			}
		}
	}

	return nil
}
