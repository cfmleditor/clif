package resolve

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
)

// lifecycleScopeAlias rewrites a lifecycle hook's scope parameter receiver
// (e.g. `arguments.appScope.cbBootstrap` in Application.cfc's onSessionEnd or
// onApplicationEnd, or `arguments.ApplicationScope.pluginManager` in an
// included .cfm lifecycle template) into the corresponding shared scope path
// (`application.cbBootstrap`, `session.user`, ...).
func lifecycleScopeAlias(variable, caller string, pr *parser.ParseResult) string {
	if pr == nil || variable == "" {
		return ""
	}

	rest := variable
	hasArgsPrefix := false

	const argsPrefix = "arguments."
	if len(variable) > len(argsPrefix) && strings.EqualFold(variable[:len(argsPrefix)], argsPrefix) {
		rest = variable[len(argsPrefix):]
		hasArgsPrefix = true
	}

	param, tail, ok := strings.Cut(rest, ".")
	if !ok || param == "" || tail == "" {
		return ""
	}

	file := fileuri.Path(pr.URI)

	// In Application.cfc lifecycle hooks, CFML passes the scopes by position:
	//   onApplicationEnd( applicationScope )
	//   onSessionEnd( sessionScope, applicationScope )
	if strings.EqualFold(filepath.Base(file), "Application.cfc") {
		if targetScope := lifecycleParamScope(pr, caller, param); targetScope != "" {
			return targetScope + "." + tail
		}

		return ""
	}

	// Included .cfm templates (e.g. Mura's onSessionEnd_include.cfm) have no
	// enclosing function signature in the same file, so match the standard
	// arguments.applicationScope.* / arguments.appScope.* / arguments.sessionScope.*
	// names when explicitly qualified with arguments.
	if hasArgsPrefix && caller == "" && strings.EqualFold(filepath.Ext(file), ".cfm") {
		switch strings.ToLower(param) {
		case "applicationscope", "appscope":
			return "application." + tail
		case "sessionscope":
			return "session." + tail
		}
	}

	return ""
}

func lifecycleParamScope(pr *parser.ParseResult, caller, param string) string {
	switch strings.ToLower(caller) {
	case "onapplicationend":
		for i := range pr.Funcs {
			f := &pr.Funcs[i]
			if !strings.EqualFold(f.Name, caller) {
				continue
			}

			if len(f.Arguments) > 0 && strings.EqualFold(f.Arguments[0].Name, param) {
				return "application"
			}

			return ""
		}
	case "onsessionend":
		for i := range pr.Funcs {
			f := &pr.Funcs[i]
			if !strings.EqualFold(f.Name, caller) {
				continue
			}

			if len(f.Arguments) > 0 && strings.EqualFold(f.Arguments[0].Name, param) {
				return "session"
			}

			if len(f.Arguments) > 1 && strings.EqualFold(f.Arguments[1].Name, param) {
				return "application"
			}

			return ""
		}
	}

	return ""
}
