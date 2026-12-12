package resolve

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
)

// Wheels constructs several commands with the same deployment Config. The
// constructor takes any, so verify the local field and the CLI handoff before
// following Config's ordinary factory methods.
func (r *Resolver) wheelsDeployConfig(pr *parser.ParseResult) string {
	if !pr.URI.IsFile() {
		return ""
	}

	file := fileuri.Path(pr.URI)

	dir := filepath.Dir(file)
	if !strings.HasSuffix(strings.ToLower(filepath.ToSlash(dir)), "/cli/lucli/services/deploy/commands") {
		return ""
	}

	arg := argumentOf(pr, "init", "config")
	if arg == nil || !arg.Required || !strings.EqualFold(arg.Type, "any") {
		return ""
	}

	writes := writesTo(pr.Assignments(), "config", writeRule{scopes: []string{"variables"}, compound: true})
	if len(writes) != 1 || !strings.EqualFold(writes[0].Target, "variables.config") || !strings.EqualFold(writes[0].ValueText(pr.Content), "arguments.config") || !strings.EqualFold(pr.FuncScopeAt(writes[0].Line).Name, "init") {
		return ""
	}

	root := filepath.Dir(dir)

	main := r.sourceMethods(filepath.Join(root, "cli", "DeployMainCli.cfc"))
	if !strings.Contains(main["init"].body, wheelsTokens("variables.loader=new modules.wheels.services.deploy.config.ConfigLoader();")) {
		return ""
	}

	loader := r.sourceMethods(filepath.Join(root, "config", "ConfigLoader.cfc"))
	if strings.Count(loader["load"].body, wheelsTokens("return")) != 1 || !strings.Contains(loader["load"].body, wheelsTokens("return new Config(")) {
		return ""
	}

	name := strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
	construct := wheelsTokens("new modules.wheels.services.deploy.commands." + name + "(cfg)")
	load := wheelsTokens("var cfg=variables.loader.load(")

	for method := range main {
		before, _, found := strings.Cut(main[method].body, construct)
		if found && strings.Contains(before, load) && strings.Count("\t"+before, "\t"+wheelsTokens("cfg=")) == 1 && !strings.Contains(before, wheelsTokens("variables.loader=")) {
			path := filepath.Join(root, "config", "Config.cfc")
			if len(r.sourceMethods(path)) > 0 {
				return path
			}
		}
	}

	return ""
}
