package resolve

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/frameworkapi"
	"github.com/cfmleditor/clif/internal/parser"
)

// ColdBox's ApplicationLoader and ModuleService inject these Env methods
// before calling configure on the app and its config/modules overrides.
// The contract belongs to the bundled ColdBox version. Let checked-out
// loaders and delegates speak for themselves.
func (r *Resolver) coldBoxConfigEnv(pr *parser.ParseResult, name, baseDir string, caller ...string) *parser.FunctionDef {
	switch strings.ToLower(name) {
	case "getsystemsetting", "getsystemproperty", "getjavasystem", "getenv":
	default:
		return nil
	}

	if len(caller) == 0 || !strings.EqualFold(caller[0], "configure") || !pr.URI.IsFile() {
		return nil
	}

	path := fileuri.Path(pr.URI)
	config := filepath.Dir(path)
	loader := "coldbox.system.web.config.ApplicationLoader"

	if strings.EqualFold(filepath.Base(config), "modules") && strings.EqualFold(filepath.Ext(path), ".cfc") {
		config = filepath.Dir(config)
		loader = "coldbox.system.web.services.ModuleService"
	} else if !strings.EqualFold(filepath.Base(path), "ColdBox.cfc") {
		return nil
	}

	if !strings.EqualFold(filepath.Base(config), "config") {
		return nil
	}

	app := filepath.Join(filepath.Dir(config), "Application.cfc")

	start := r.sourceMethods(app)["onapplicationstart"].body
	if !strings.Contains(start, wheelsTokens("application.cbBootstrap=new coldbox.system.Bootstrap(")) {
		return nil
	}

	delegate := r.ComponentPath("coldbox.system.core.delegates.Env", baseDir)
	if !frameworkapi.IsStub(delegate) || !frameworkapi.IsStub(r.ComponentPath(loader, baseDir)) {
		return nil
	}

	return r.funcInFile(delegate, name)
}
