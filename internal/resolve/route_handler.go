package resolve

import (
	"path/filepath"
	"strings"

	cfpath "github.com/cfmleditor/clif/internal/path"
)

// RouteHandler is the file of handler, as the ColdBox router in file names it
// (`users`, `api.users`), or "". ColdBox keeps a module's handlers in the
// handlers folder beside its config or its ModuleConfig.cfc, so that is where
// they are looked for, and then in base, the application's folder. A file that
// only has the name, in another module or among the models, is no answer.
func (r *Resolver) RouteHandler(file, handler, base string) string {
	if handler == "" {
		return ""
	}

	module := filepath.Dir(file)
	if strings.EqualFold(filepath.Base(module), "config") {
		module = filepath.Dir(module)
	}

	for _, at := range []struct{ name, dir string }{
		{"handlers." + handler, module}, {"handlers." + handler, base}, {handler, base},
	} {
		if p := cfpath.ResolvePathCached(at.name, at.dir, r.effectiveMappings(at.dir), r.dirs()); p != "" {
			return p
		}
	}

	return ""
}
