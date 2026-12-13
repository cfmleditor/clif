package resolve

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/frameworkapi"
	cfpath "github.com/cfmleditor/clif/internal/path"
)

// Look in source layouts only after normal components and mappings miss.
func (r *Resolver) sourceLayoutPath(component, baseDir string) string {
	// LuCLI supplies this parent at runtime. The modules namespace is
	// generic, so only supply it beside a named module manifest with a main.
	if strings.EqualFold(component, "modules.BaseModule") && baseDir != "" && r.lucliModuleName(baseDir) != "" {
		return frameworkapi.For([]string{"lucli"}).Path(component)
	}

	// Lucee mounts its CFML context as /lucee. Only use the plugin
	// parent from the enclosing admin plugin tree.
	if strings.EqualFold(component, "lucee.admin.plugin.Plugin") {
		parent := filepath.Dir(baseDir)
		if strings.HasSuffix(strings.ToLower(filepath.ToSlash(parent)), "/cfml/context/admin/plugin") {
			return cfpath.ResolvePathCached("Plugin", parent, nil, r.dirs())
		}
	}

	if component == "[extends]" && strings.HasSuffix(strings.ToLower(filepath.ToSlash(baseDir)), "/wheels/migrator/templates") {
		return cfpath.ResolvePathCached("Migration", filepath.Dir(baseDir), nil, r.dirs())
	}

	const prefix = "commandbox.modules."
	if len(component) > len(prefix) && strings.EqualFold(component[:len(prefix)], prefix) {
		// An installed module's long name can also be spelled through the
		// mapping the module registers. Require the actual module mapping.
		module, rest, ok := strings.Cut(component[len(prefix):], ".")
		if ok && isElementBase(rest) {
			if wb := r.wirebox(); wb != nil {
				if root := wb.cfmappings[strings.ToLower(module)]; root != "" {
					return cfpath.ResolvePathCached(rest, root, nil, r.dirs())
				}
			}
		}
	}

	if baseDir != "" && r.NativeEngine == "lucee" && isDottedName(component) {
		file := filepath.Join(baseDir, strings.ReplaceAll(component, ".", string(filepath.Separator))+".lucee")
		if info, err := r.fs().Stat(file); err == nil && info.Mode().IsRegular() {
			return file
		}
	}

	return ""
}
