package resolve

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

// The DI/1 parent is another bean factory. Check its shared operations
// against the local factory only, since other parent implementations
// can supply extra operations.
func (r *Resolver) frameworkDependency(pr *parser.ParseResult, c *parser.CallSite, dir string) string {
	if pr == nil || !pr.URI.IsFile() {
		return ""
	}

	switch {
	case strings.EqualFold(c.Variable, "variables.parent") && strings.EqualFold(c.FuncName, "containsBean") && len(c.Chain) == 0:
		file := fileuri.Path(pr.URI)
		if !strings.EqualFold(filepath.Base(file), "ioc.cfc") || lex.IndexFold(pr.Content, "variables._di1_version") < 0 {
			return ""
		}

		writes := writesTo(pr.Assignments(), "parent", writeRule{scopes: []string{"variables"}, compound: true})
		if len(writes) == 1 && strings.EqualFold(writes[0].Target, "variables.parent") && (strings.EqualFold(writes[0].ValueText(pr.Content), "parent") || strings.EqualFold(writes[0].ValueText(pr.Content), "arguments.parent")) && argumentOf(pr, "setParent", "parent") != nil && strings.EqualFold(pr.FuncScopeAt(writes[0].Line).Name, "setParent") && hasWrittenFunc(pr, "containsBean") {
			return file
		}
	case strings.EqualFold(c.Variable, "arguments.container"):
		arg := argumentOf(pr, c.Caller, "container")
		if arg == nil || !arg.Required || arg.Type != "" && !strings.EqualFold(arg.Type, "any") {
			return ""
		}

		scope, ok := funcScope(pr, c.Caller)
		if !ok || len(writesTo(onLines(pr.Assignments(), scope.Start, scope.End), "container", writeRule{scopes: []string{"arguments"}, compound: true})) != 0 {
			return ""
		}

		if strings.EqualFold(c.Caller, "register") {
			for _, iface := range pr.Implements {
				if strings.EqualFold(iface, "wheels.ServiceProviderInterface") {
					return r.ComponentPath("wheels.Injector", dir)
				}
			}
		}

		if strings.HasSuffix(strings.ToLower(filepath.ToSlash(fileuri.Path(pr.URI))), "/wheels/packageloader.cfc") && (strings.EqualFold(c.Caller, "$snapshotContainerBindings") || strings.EqualFold(c.Caller, "$restoreContainerBindings")) {
			return r.ComponentPath("wheels.Injector", dir)
		}
	}

	return ""
}
