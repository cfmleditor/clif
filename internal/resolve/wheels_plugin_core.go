package resolve

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
)

// A Wheels plugin overriding a controller helper can call its original
// through core. Only follow a same-name call when the loaded controller
// integrates that public method and the plugin loader preserves the snapshot.
func (r *Resolver) wheelsPluginCore(pr *parser.ParseResult, call *parser.CallSite, dir string) string {
	if pr == nil || !pr.URI.IsFile() || len(call.Chain) != 0 || !strings.EqualFold(call.Caller, call.FuncName) {
		return ""
	}

	file := fileuri.Path(pr.URI)

	folder := filepath.Dir(file)
	if !strings.Contains(strings.ToLower(filepath.ToSlash(folder)), "/plugins/") || !strings.EqualFold(filepath.Base(file), filepath.Base(folder)+".cfc") {
		return ""
	}

	if _, err := r.fs().Stat(filepath.Join(folder, "plugin.json")); !errors.Is(err, fs.ErrNotExist) {
		return ""
	}

	if r.builtinCallShadowed("core", call.Line, call.Caller, pr) || pr.HasScopedAssignment(parser.ScopeVariables, "core") || !r.sourceMethods(file)[strings.ToLower(call.Caller)].public {
		return ""
	}
	// The line-based local lookup excludes assignments on the call line.
	// A plugin writing core or its members may have replaced the snapshot.
	writes := pr.Assignments()
	for i := range writes {
		target := strings.ToLower(writes[i].Target)

		target = strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(target, "local."), "variables."), "arguments.")
		if target == "core" || strings.HasPrefix(target, "core.") || strings.HasPrefix(target, "core[") {
			return ""
		}
	}

	controller := r.ComponentPath("wheels.Controller", dir)

	plugins := r.ComponentPath("wheels.Plugins", dir)
	if controller == "" || plugins == "" || !samePath(filepath.Dir(controller), filepath.Dir(plugins)) {
		return ""
	}

	loader := r.sourceMethods(plugins)
	if !wheelsPluginTarget(pr.Content, loader) || !strings.Contains(loader["$initializemixins"].body, wheelsCoreSnapshot) || !strings.Contains(r.sourceMethods(controller)["ondicomplete"].body, wheelsTokens("$pluginObj().$initializeMixins(variables);")) {
		return ""
	}

	parent := r.ComponentPath(r.extendsOfPath(controller), filepath.Dir(controller))
	if !r.wheelsObjectIntegrates(controller) || !r.wheelsObjectExtendsGlobal([]string{controller, parent}, 0) || r.funcInFile(controller, call.FuncName) != nil {
		return ""
	}

	if def := r.wheelsObjectPackageFunc(controller, call.FuncName); def != nil {
		return fileuri.Path(def.URI)
	}

	return ""
}

var wheelsCoreSnapshot = wheelsTokens(`
 if(!structKeyExists(variablesScope,"core")){
 variablesScope.core={};
 structAppend(variablesScope.core,variablesScope);
 structDelete(variablesScope.core,"$wheels");
 }
 structAppend(variablesScope,application[local.appKey].mixins[local.className],true);
`)

func wheelsPluginTarget(content string, loader map[string]wheelsMethod) bool {
	tokens := wheelsTokens(content)

	header, rest, ok := strings.Cut(tokens, wheelsTokens("{"))
	if !ok || strings.Contains(rest, wheelsTokens("mixin=")) {
		return false
	}

	switch header {
	case wheelsTokens("component"):
		return loader["$defaultmixintarget"].body == wheelsTokens(`return "global";`)
	case wheelsTokens(`component mixin="controller"`):
		return true
	}

	return false
}
