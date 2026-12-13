package resolve

import (
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// Try Outer$Child only after looking for a literal file of that name.
func (r *Resolver) subcomponentMethod(comp, method, dir string) *parser.FunctionDef {
	outer, child, ok := strings.Cut(comp, "$")
	if !ok || outer == "" || !isWordText(child) || r.NativeEngine == "adobe" {
		return nil
	}

	path := r.ComponentPath(outer, dir)
	if path == "" {
		return nil
	}

	source := r.sourceInfo(path)

	start, end, ok := parser.SubcomponentBounds(source.content, child)
	if !ok {
		return nil
	}

	var found *parser.FunctionSpan

	spans := source.functionSpans()
	for i := range spans {
		s := &spans[i]
		if s.Start < start || s.End > end || !strings.EqualFold(s.Name, method) {
			continue
		}

		if found != nil || s.Kind != parser.FunctionDeclared && s.Kind != parser.FunctionTag || s.Access != "" && !strings.EqualFold(s.Access, "public") && !strings.EqualFold(s.Access, "remote") {
			return nil
		}

		found = s
	}

	if found != nil {
		// Line and name must identify the child uniquely in the file index.
		for i := range spans {
			other := &spans[i]
			if other != found && other.Line == found.Line && strings.EqualFold(other.Name, method) {
				return nil
			}
		}

		for _, def := range r.EnsureIndexed(path) {
			if int(def.Line) == found.Line && strings.EqualFold(def.Name, method) && !def.Generated {
				return def
			}
		}
	}

	return nil
}
