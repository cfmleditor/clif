package server

import (
	"path/filepath"
	"slices"
	"strings"

	cfpath "github.com/cfmleditor/clif/internal/path"
	routepkg "github.com/cfmleditor/clif/internal/route"
)

type routeOwnerCache struct {
	shown map[string]bool
	refs  map[string][]routepkg.Ref
}

// missesInEveryController reports whether ref, which names no controller and
// so means the one that runs file, has no target in any that can: a base
// controller's action may be its subclass's, and a shared view belongs to
// whoever shows it.
func (s *Server) missesInEveryController(r *routepkg.Resolver, file string, ref *routepkg.Ref, roots []string, cache *routeOwnerCache) bool {
	if !strings.EqualFold(filepath.Ext(file), ".cfc") {
		if cache == nil {
			cache = &routeOwnerCache{shown: map[string]bool{}, refs: map[string][]routepkg.Ref{}}
		}

		key := strings.ToLower(file)
		if res, ok := cache.shown[key]; ok {
			return res
		}

		res := s.shownByOwnController(r, file, roots, map[string]bool{}, cache)
		cache.shown[key] = res

		return res
	}

	// Until the workspace is read, its subclasses are not known.
	if len(s.WorkspaceFolders) > 0 && !s.workspaceIndexed.Load() {
		return false
	}

	subclasses := s.collectTransitiveSubtypes(file, false)

	// The framework's own name for a base, that nothing here extends yet.
	if len(subclasses) == 0 && strings.EqualFold(filepath.Base(file), "Controller.cfc") {
		return false
	}

	for _, sub := range subclasses {
		if len(r.ResolveFrom(sub, ref)) > 0 || s.componentHandlesMissingAction(sub) {
			return false
		}
	}

	return true
}

// shownByOwnController reports whether view is known to be shown by the
// controller its folder is named after: one of that controller's actions has
// its name, or the controller names it, or another view in the folder does
// that is itself shown so.
func (s *Server) shownByOwnController(r *routepkg.Resolver, view string, roots []string, seen map[string]bool, cache *routeOwnerCache) bool {
	key := strings.ToLower(view)
	if seen[key] {
		return false
	}

	seen[key] = true

	controller := ownController(r, view, roots)
	if controller == "" {
		return false
	}

	name := strings.TrimSuffix(filepath.Base(view), filepath.Ext(view))
	if s.getResolver().HandlerAction(controller, name) != nil || s.showsView(r, controller, view, cache) {
		return true
	}

	dir := filepath.Dir(view)

	entries, err := s.refsFS().ReadDir(dir)
	if err != nil {
		return false
	}

	for _, entry := range entries {
		sibling := filepath.Join(dir, entry.Name())
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(sibling), ".cfm") || seen[strings.ToLower(sibling)] {
			continue
		}

		if !s.showsView(r, sibling, view, cache) {
			continue
		}

		if s.shownByOwnController(r, sibling, roots, seen, cache) {
			return true
		}
	}

	return false
}

// ownController is the file of the controller the folder of view is named
// after, or "".
func ownController(r *routepkg.Resolver, view string, roots []string) string {
	own := r.Named(view, &routepkg.Ref{Route: ".index"})
	for _, expected := range routepkg.ExpectedControllers(&r.Config, own.Value) {
		if file := controllerFile(r, expected.Component, roots); file != "" {
			return file
		}
	}

	return ""
}

// showsView reports whether a call in file shows view.
func (s *Server) showsView(r *routepkg.Resolver, file, view string, cache *routeOwnerCache) bool {
	key := strings.ToLower(file)

	refs, cached := cache.refs[key]
	if !cached {
		content, ok := s.getDocument(cfpath.ToURI(file))
		if !ok {
			text, err := s.readDiskFile(file)
			if err != nil {
				cache.refs[key] = nil

				return false
			}

			content = text
		}

		all := routepkg.Scan(content, &r.Config)
		for i := range all {
			if all[i].Source == routepkg.SourceFunctionArg && routepkg.NamesView(all[i].Name) {
				refs = append(refs, all[i])
			}
		}

		cache.refs[key] = refs
	}

	for i := range refs {
		targets := r.ResolveFrom(file, &refs[i])
		if slices.ContainsFunc(targets, func(t routepkg.Target) bool { return t.Kind == routepkg.KindView && cfpath.SamePath(t.Path, view) }) {
			return true
		}
	}

	return false
}
