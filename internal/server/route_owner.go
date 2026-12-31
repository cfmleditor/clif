package server

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	cfpath "github.com/cfmleditor/clif/internal/path"
	routepkg "github.com/cfmleditor/clif/internal/route"
)

// missesInEveryController reports whether ref, which names no controller and
// so means the one that runs file, has no target in any that can: a base
// controller's action may be its subclass's, and a shared view belongs to
// whoever shows it.
func (s *Server) missesInEveryController(r *routepkg.Resolver, file string, ref *routepkg.Ref, roots []string) bool {
	if !strings.EqualFold(filepath.Ext(file), ".cfc") {
		return s.shownByOwnController(r, file, roots, map[string]bool{})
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
func (s *Server) shownByOwnController(r *routepkg.Resolver, view string, roots []string, seen map[string]bool) bool {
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
	if s.getResolver().HandlerAction(controller, name) != nil || s.showsView(r, controller, view) {
		return true
	}

	entries, err := os.ReadDir(filepath.Dir(view))
	if err != nil {
		return false
	}

	for _, entry := range entries {
		sibling := filepath.Join(filepath.Dir(view), entry.Name())
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(sibling), ".cfm") || !s.showsView(r, sibling, view) {
			continue
		}

		if s.shownByOwnController(r, sibling, roots, seen) {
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
func (s *Server) showsView(r *routepkg.Resolver, file, view string) bool {
	content, ok := s.getDocument(cfpath.ToURI(file))
	if !ok {
		text, err := s.readDiskFile(file)
		if err != nil {
			return false
		}

		content = text
	}

	refs := routepkg.Scan(content, &r.Config)
	for i := range refs {
		if refs[i].Source != routepkg.SourceFunctionArg || !routepkg.NamesView(refs[i].Name) {
			continue
		}

		targets := r.ResolveFrom(file, &refs[i])
		if slices.ContainsFunc(targets, func(t routepkg.Target) bool { return t.Kind == routepkg.KindView && cfpath.SamePath(t.Path, view) }) {
			return true
		}
	}

	return false
}
