package server

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	routepkg "github.com/cfmleditor/clif/internal/route"
	"go.lsp.dev/protocol"
)

// routeMoves changes the framework routes that lead to controllers and views
// that move. Nil where no route is followed, or nothing one leads to moves.
type routeMoves struct {
	srv    *Server
	routes *routepkg.Resolver
	moved  []fileRenamePlan
	byFile map[string]string // the new path, by the lowercased old one
	names  map[string]bool   // what a route to one of them is written with, lowercased

	actions map[string]map[string]bool // of a controller renamed, by its last word: the names of its functions, lowercased

	left  []string // the calls that draw a route and could not be changed
	maybe []string // where a file writes what may be a route, and leads nowhere
}

func (s *Server) newRouteMoves(plans []fileRenamePlan) *routeMoves {
	r := s.routeResolver()
	if r == nil {
		return nil
	}

	m := &routeMoves{srv: s, routes: r, byFile: map[string]string{}, names: map[string]bool{}, actions: map[string]map[string]bool{}}

	for i := range plans {
		p := &plans[i]
		if r.Config.PerApplication && routepkg.Section(p.oldPath) == "" && routepkg.Section(filepath.Dir(p.oldPath)) == "" && !inFolder(p.oldPath, "views") && !inFolder(p.oldPath, "layouts") {
			continue
		}

		m.moved = append(m.moved, *p)

		m.byFile[strings.ToLower(p.oldPath)] = p.newPath
		if p.isCFC && !strings.EqualFold(componentBase(p.oldPath), componentBase(p.newPath)) {
			names := map[string]bool{}

			defs := s.index.FunctionsForFile(cfpath.ToURI(p.oldPath))
			for k := range defs {
				if !defs[k].Private && !defs[k].Generated {
					names[strings.ToLower(defs[k].Name)] = true
				}
			}

			m.actions[componentBase(p.oldPath)] = names
		}

		m.names[strings.TrimPrefix(strings.ToLower(componentBase(p.oldPath)), "_")] = true
	}

	if len(m.byFile) == 0 {
		return nil
	}

	return m
}

// inFolder reports whether file is below a folder called name.
func inFolder(file, name string) bool {
	return slices.ContainsFunc(strings.Split(filepath.ToSlash(filepath.Dir(file)), "/"), func(seg string) bool { return strings.EqualFold(seg, name) })
}

// movedTarget is the one target that moves, and where to.
func (m *routeMoves) movedTarget(targets []routepkg.Target) (t *routepkg.Target, to string) {
	for i := range targets {
		if to, ok := m.byFile[strings.ToLower(filepath.Clean(targets[i].Path))]; ok {
			return &targets[i], to
		}
	}

	return nil, ""
}

// edits are the changes to the routes in a file.
func (m *routeMoves) edits(file, content string) []protocol.TextEdit {
	if m == nil {
		return nil
	}

	// Route declaration files can target a plural controller from a singular
	// `.resource("user")` or default `.root()` without spelling the controller's
	// file name, so never skip them via the basename prefilter.
	base := filepath.Base(file)
	if !strings.EqualFold(base, "routes.cfm") && !strings.EqualFold(base, "Router.cfc") && !m.mayName(content) {
		return nil
	}

	var (
		found    []routepkg.Edit
		followed [][2]int // the routes that lead somewhere
	)

	refs := routepkg.Scan(content, &m.routes.Config)
	for i := range refs {
		ref := &refs[i]
		if !m.routes.Follows(file, ref) {
			continue
		}

		targets := m.routes.ResolveFrom(file, ref)
		if len(targets) > 0 {
			followed = append(followed, [2]int{int(ref.Start), int(ref.End)})
		}

		// An action and the view it shows: a route names the first.
		for k := range targets {
			t, to := m.movedTarget(targets[k : k+1])
			if t == nil {
				continue
			}

			if e, ok := m.routes.MoveTarget(ref, targets, k, to); ok {
				found = append(found, e)

				break
			}
		}
	}

	for _, l := range m.routes.Layouts(file, content) {
		if to, moves := m.byFile[strings.ToLower(filepath.Clean(l.Path))]; moves {
			if moved := routepkg.MovedName(content[l.Start:l.End], l.Path, to); moved != "" {
				found = append(found, routepkg.Edit{Start: l.Start, End: l.End, Text: moved})
			}
		}
	}

	found = append(found, m.drawn(file, content, found)...)
	for i := range found {
		followed = append(followed, [2]int{found[i].Start, found[i].End + len("##") + 1}) // to where the action starts
	}

	m.unfollowed(file, content, followed)

	if len(found) == 0 {
		return nil
	}

	lines := parser.NewLineTable(content)
	out := make([]protocol.TextEdit, 0, len(found))

	for i := range found {
		e := &found[i]
		out = append(out, protocol.TextEdit{Range: offsetRange(content, lines, e.Start, e.End), NewText: e.Text})
	}

	return out
}

// unfollowed notes where a file writes a route to an action of a controller
// that is renamed, `users.show`, other than those that lead somewhere.
func (m *routeMoves) unfollowed(file, content string, followed [][2]int) {
	var parsed *parser.ParseResult

	for section, names := range m.actions {
		for from := 0; ; {
			at := pairAt(content, from, section, func(name string) bool { return names[strings.ToLower(name)] })
			if at < 0 {
				break
			}

			from = at + 1

			if slices.ContainsFunc(followed, func(f [2]int) bool { return at >= f[0] && at < f[1] }) {
				continue
			}

			if parsed == nil {
				parsed = snapshotParse(cfpath.ToURI(file), content)
			}

			lines := parsed.LineTable()
			line := lines.LineOf(at)

			lineStart, _ := lines.Start(line)
			if col := at - lineStart; !parsed.InScriptCode(content, line, col) && !parsed.InComment(content, line, col) {
				m.maybe = append(m.maybe, fmt.Sprintf("%s/%s:%d", filepath.Base(filepath.Dir(file)), filepath.Base(file), line+1))
			}
		}
	}
}

func (m *routeMoves) mayName(content string) bool {
	if len(m.names) > 16 {
		return true
	}

	for name := range m.names {
		if lex.IndexFold(content, name) >= 0 {
			return true
		}
	}

	return false
}

// drawn are the changes to the routes a file draws to a controller that moves.
// written are those to the routes it spells, which are not changed again.
func (m *routeMoves) drawn(file, content string, written []routepkg.Edit) []routepkg.Edit {
	drawn, targets := m.routes.DrawnRoutes(file), m.routes.Drawn

	if strings.EqualFold(filepath.Base(file), "Router.cfc") {
		drawn = routepkg.ScanDeclarativeRoutes(file, content)
		targets = func(file string, dr *routepkg.DeclarativeRoute) []routepkg.Target {
			return m.routes.ResolveFrom(file, &routepkg.Ref{Value: dr.Handler + "." + dr.Action, Name: "to"})
		}
	}

	var found []routepkg.Edit

	done := map[int]bool{} // the calls seen to

	for i := range drawn {
		dr := &drawn[i]
		if dr.Handler == "" || done[dr.Start] ||
			slices.ContainsFunc(written, func(e routepkg.Edit) bool { return e.Start >= dr.Start && e.Start < dr.End }) {
			continue
		}

		t, to := m.movedTarget(targets(file, dr))
		if t == nil || t.Kind != routepkg.KindController {
			continue
		}

		done[dr.Start] = true

		if moved := routepkg.MovedName(dr.Handler, t.Path, to); moved != "" {
			if edits, ok := routepkg.MoveHandler(file, content, dr, moved); ok {
				found = append(found, edits...)

				continue
			}
		}

		m.left = append(m.left, fmt.Sprintf("%s:%d", filepath.Base(file), dr.Line+1))
	}

	return found
}

// report says what is left for the user to do: the routes that could not be
// changed, and the folders of views the framework no longer finds.
func (m *routeMoves) report() {
	if m == nil {
		return
	}

	var say []string

	if len(m.left) > 0 {
		say = append(say, "The routes drawn to the old name could not be changed at "+strings.Join(m.left, ", ")+".")
	}

	if len(m.maybe) > 0 {
		say = append(say, "What may be routes to the old name could not be followed, and is as it was, at "+somePlaces(m.maybe)+".")
	}

	for i := range m.moved {
		old, to := m.moved[i].oldPath, m.moved[i].newPath
		if !cfpath.IsCFCFile(old) || strings.EqualFold(componentBase(old), componentBase(to)) {
			continue
		}

		if dir := m.viewsOf(old); dir != "" {
			say = append(say, fmt.Sprintf("The views of '%s' are still in %s/%s: rename that folder too.",
				componentBase(to), filepath.Base(filepath.Dir(dir)), filepath.Base(dir)))
		}
	}

	if len(say) > 0 {
		slices.Sort(say)
		m.srv.notifyWarning(context.Background(), strings.Join(say, " "))
	}
}

// viewsOf is the folder of the views a controller shows by its name, or ""
// where it has none or they move with it.
func (m *routeMoves) viewsOf(controller string) string {
	defs := m.srv.index.FunctionsForFile(cfpath.ToURI(controller))
	for i := range defs {
		targets := m.routes.OwnAction(controller, defs[i].Name)
		for k := range targets {
			t := &targets[k]

			dir := filepath.Dir(t.Path)
			if _, moves := m.byFile[strings.ToLower(filepath.Clean(t.Path))]; t.Kind == routepkg.KindView && !moves && strings.EqualFold(filepath.Base(dir), componentBase(controller)) {
				return dir
			}
		}
	}

	return ""
}
