package resolve

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
)

// WireBox registration returns mapping metadata, even when the instance
// path is dynamic. Check the locked creation branch and the existing
// registration lookup against the same installation's Mapping class.
func (r *Resolver) wireBoxRegistrationReturn(fd *parser.FunctionDef) string {
	if !strings.EqualFold(fd.Name, "registerNewInstance") || !fd.URI.IsFile() || fd.ReturnType != "" || fd.Generated {
		return ""
	}

	file := fileuri.Path(fd.URI)

	dir := filepath.Dir(file)
	if !samePath(file, r.ComponentPath("coldbox.system.ioc.Injector", dir)) {
		return ""
	}

	method := r.sourceMethods(file)["registernewinstance"]
	// Lock attributes (including the interpolated name) vary by version.
	header, body, found := strings.Cut(method.body, wheelsTokens("{"))
	if !found || !method.public || !strings.HasPrefix(header, wheelsTokens("lock")) || strings.Contains(header, ";") {
		return ""
	}

	const branches = `if(not variables.binder.mappingExists(arguments.name)){
 var mapping = new coldbox.system.ioc.config.Mapping(arguments.name)
 .setType(variables.binder.TYPES.CFC)
 .setPath(arguments.instancePath);
 variables.binder.setMapping(arguments.name,mapping);
 return mapping;
 }
 }
 return variables.binder.getMapping(arguments.name);`
	if body != wheelsTokens(branches) {
		return ""
	}

	binder := r.ComponentPath("coldbox.system.ioc.config.Binder", dir)

	mapping := r.ComponentPath("coldbox.system.ioc.config.Mapping", dir)
	if !samePath(binder, filepath.Join(dir, "config", "Binder.cfc")) || !samePath(mapping, filepath.Join(dir, "config", "Mapping.cfc")) {
		return ""
	}

	getter := r.funcInFile(binder, "getMapping")
	if getter == nil || !samePath(mapping, r.besideDeclaring(getter, getter.ReturnType)) {
		return ""
	}

	for _, name := range []string{"setType", "setPath"} {
		if setter := r.funcInFile(mapping, name); setter == nil || !setter.Generated {
			return ""
		}
	}

	return mapping
}
