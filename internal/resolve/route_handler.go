package resolve

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"

	cfpath "github.com/cfmleditor/clif/internal/path"
)

// ModuleDirs are the folders of the ColdBox modules called name, by folder or
// by alias, the nearest to the file near first: a workspace of several
// applications can hold a module of one name in each.
func (r *Resolver) ModuleDirs(name, near string) []string {
	wb := r.wirebox()
	if wb == nil {
		return nil
	}

	dirs := slices.Clone(wb.modules[strings.ToLower(name)])
	near = filepath.ToSlash(near)

	slices.SortFunc(dirs, func(a, b string) int {
		return cmp.Or(
			cmp.Compare(cfpath.URIDistance(near, filepath.ToSlash(a)), cfpath.URIDistance(near, filepath.ToSlash(b))),
			cmp.Compare(a, b),
		)
	})

	return dirs
}

// ModuleOfHandler is the name of the ColdBox module file is a handler of, its
// folder's, and the handler's dotted path below handlers/. ok is false for any
// other file.
func (r *Resolver) ModuleOfHandler(file string) (module, handler string, ok bool) {
	wb := r.wirebox()
	if wb == nil || len(wb.modules) == 0 || !strings.EqualFold(filepath.Ext(file), ".cfc") {
		return "", "", false
	}

	// The folder above the outermost handlers/ of the innermost module.
	for dir := filepath.Dir(file); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if !strings.EqualFold(filepath.Base(dir), "handlers") {
			continue
		}

		of := filepath.Dir(dir)
		name := filepath.Base(of)

		if !slices.Contains(wb.modules[strings.ToLower(name)], of) {
			continue
		}

		rel, err := filepath.Rel(dir, file)
		if err != nil {
			return "", "", false
		}

		rel = filepath.ToSlash(rel[:len(rel)-len(".cfc")])

		return name, strings.ReplaceAll(rel, "/", "."), true
	}

	return "", "", false
}

// RouteHandler is the file of handler, as the ColdBox router in file names it
// (`users`, `api.users`), or "". ColdBox keeps a module's handlers in the
// handlers folder beside its config or its ModuleConfig.cfc, so that is where
// they are looked for, and then in base, the application's folder. A file that
// only has the name, in another module or among the models, is no answer.
func (r *Resolver) RouteHandler(file, handler, base string) string {
	if handler == "" {
		return ""
	}

	// `shop:api.users` is a handler of the module shop.
	if name, of, ok := strings.Cut(handler, ":"); ok {
		for _, dir := range r.ModuleDirs(name, file) {
			if p := cfpath.ResolvePathCached("handlers."+of, dir, r.effectiveMappings(dir), r.dirs()); p != "" {
				return p
			}
		}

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
