package resolve

import (
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
)

// cborm's resource handler requires each subclass to inject its entity
// service as ormService. The specific entity varies, the builder API does not.
func (r *Resolver) resourceCriteria(pr *parser.ParseResult, ts []parser.Token) bool {
	if len(ts) < 7 || !strings.EqualFold(producerPath(ts[:3]), "variables.ormService") || ts[3].Kind != parser.TokDot || !isNewCriteriaChain(ts[4:], r.isBuilderMethod) {
		return false
	}

	if len(writesTo(pr.Assignments(), "ormService", writeRule{scopes: []string{"variables"}, compound: true})) != 0 {
		return false
	}

	return r.resourceHandler(pr)
}

func (r *Resolver) resourceHandler(pr *parser.ParseResult) bool {
	const base = "cborm.models.resources.BaseHandler"

	return strings.EqualFold(pr.Extends, base) || pr.Extends != "" && r.extendsReaches(fileuri.Path(pr.URI), base, "/cborm/models/resources/basehandler.cfc")
}

// Trace arguments.criteria from the last write before the chain starts,
// including when an earlier when() spans several lines.
func (r *Resolver) criteriaArgumentChain(pr *parser.ParseResult, chain []parser.Token) bool {
	if len(chain) < 3 || !strings.EqualFold(producerPath(chain[:3]), "arguments.criteria") {
		return false
	}

	scope, ok := enclosingScope(pr, conv.Uint32(int(chain[0].Line)))
	if !ok {
		return false
	}

	writes := onLines(pr.Assignments(), scope.Start, int(chain[0].Line))
	for i := len(writes) - 1; i >= 0; i-- {
		a := &writes[i]
		if a.At >= chain[0].Offset {
			continue
		}

		if strings.EqualFold(a.Target, "arguments") {
			return false
		}

		if !strings.EqualFold(a.Target, "arguments.criteria") {
			continue
		}

		if a.Op != parser.AssignSet || !a.StartsStatement() || a.Value[1] > chain[0].Offset {
			return false
		}

		rhs := producerTokens(a.ValueText(pr.Content))
		direct := isNewCriteriaChain(rhs, r.isBuilderMethod) && !hasWrittenFunc(pr, "newCriteria") && r.resourceHandler(pr)

		return (direct || r.resourceCriteria(pr, rhs)) && isNewCriteriaChain(append(producerTokens("newCriteria()"), chain[3:]...), r.isBuilderMethod)
	}

	return false
}

func (r *Resolver) localResourceCriteria(pr *parser.ParseResult, variable string, line uint32) bool {
	if !isIdent(variable) || pr.Extends == "" || !strings.EqualFold(pr.Extends, "cborm.models.resources.BaseHandler") {
		return false
	}

	scope, ok := enclosingScope(pr, line)
	if !ok {
		return false
	}

	a, rhs, ok := lastAssignmentTo(pr.Assignments(), pr.Content, variable, scope.Start, int(line))

	return ok && a.Local && r.resourceCriteria(pr, producerTokens(rhs))
}

// The builder forwards restriction calls dynamically. onMissingMethod alone
// does not prove that an arbitrary call on an inferred receiver is valid.
func (r *Resolver) knownCriteriaMember(method, dir string) bool {
	if method == "" || r.ResolveFunc(builderComponent, method, dir) != nil || r.ResolveFunc(restrictionsComponent, method, dir) != nil {
		return true
	}

	// cborm defines $and/$or on Restrictions to avoid CFML keyword collisions
	// and forwards bare and()/or() calls through onMissingMethod.
	return r.ResolveFunc(restrictionsComponent, "$"+method, dir) != nil
}
