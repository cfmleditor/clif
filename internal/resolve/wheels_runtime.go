package resolve

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
)

// Wheels chooses a concrete adapter at runtime. Its model includes share
// Model.cfc's variables scope. Migrators take a ColumnDefinition instead.
func (r *Resolver) wheelsDatabaseOrLifecycle(variable, caller, method string, pr *parser.ParseResult, baseDir string) string {
	if pr == nil || !pr.URI.IsFile() {
		return ""
	}

	switch {
	case strings.EqualFold(variable, "variables.wheels.class.adapter"):
		path := strings.ToLower(filepath.ToSlash(fileuri.Path(pr.URI)))
		if strings.HasSuffix(path, "/wheels/model.cfc") || strings.HasSuffix(path, ".cfm") && strings.HasSuffix(filepath.ToSlash(filepath.Dir(path)), "/wheels/model") {
			// The engine-specific implementation also supplies methods
			// absent on Base. Only use Base for methods it actually declares.
			base := r.ComponentPath("wheels.databaseAdapters.Base", baseDir)
			if base != "" && method != "" && r.LookupFuncWithExtends(base, method) != nil {
				return base
			}
		}
	case strings.EqualFold(variable, "arguments.column"):
		if !strings.EqualFold(caller, "addColumnToTable") && !strings.EqualFold(caller, "changeColumnInTable") {
			return ""
		}

		arg := argumentOf(pr, caller, "column")
		if arg == nil || (arg.Type != "" && !strings.EqualFold(arg.Type, "any")) {
			return ""
		}

		scope, ok := funcScope(pr, caller)
		if !ok || len(writesTo(onLines(pr.Assignments(), scope.Start, scope.End), "column", writeRule{scopes: []string{"arguments"}, compound: true})) != 0 {
			return ""
		}

		path := strings.ToLower(filepath.ToSlash(fileuri.Path(pr.URI)))
		if strings.HasSuffix(path, "/wheels/databaseadapters/abstract.cfc") || strings.HasSuffix(path, "migrator.cfc") && strings.HasSuffix(filepath.ToSlash(filepath.Dir(filepath.Dir(path))), "/wheels/databaseadapters") {
			return r.ComponentPath("wheels.migrator.ColumnDefinition", baseDir)
		}
	case strings.EqualFold(variable, "arguments.applicationScope.wo"):
		if (!strings.EqualFold(caller, "onApplicationEnd") && !strings.EqualFold(caller, "onSessionEnd")) || !strings.EqualFold(filepath.Base(fileuri.Path(pr.URI)), "Application.cfc") {
			return ""
		}
		// End hooks receive the application scope by argument. Require its
		// startup binding to the global object in this same Application.cfc.
		found := false

		assignments := pr.Assignments()
		for i := range assignments {
			a := &assignments[i]
			if strings.EqualFold(a.Target, "application.wo") {
				if !strings.EqualFold(a.ValueText(pr.Content), `application.wheelsdi.getInstance("global")`) {
					return ""
				}

				found = true
			}
		}

		if found {
			return r.ComponentPath("wheels.Global", baseDir)
		}
	}

	return ""
}
