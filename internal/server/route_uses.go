package server

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/frameworkapi"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/refs"
	routepkg "github.com/cfmleditor/clif/internal/route"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// routeUse is a place a framework is told of a controller's action by name: a
// route, `redirectTo( action = "show" )`, the line of config/routes.cfm that
// draws one, or a list of the controller's methods, `filters( only = "show" )`.
type routeUse struct {
	file string
	rng  protocol.Range
	at   int // where rng starts, as a byte offset

	// implied is why the text at rng does not spell the action, though the
	// framework gets there by its name: "" where it does.
	implied string

	// drawn is the route of a route file it is, where it is implied there.
	drawn *routepkg.DeclarativeRoute

	// free is a use by a route's own name, which the action's does not change.
	free bool
}

// actionUses looks for the uses of one action.
type actionUses struct {
	srv    *Server
	routes *routepkg.Resolver
	name   string
	family []string // the files that declare it
	views  []string // the views it shows by default
	found  []routeUse
}

// scannedRoutes is the routes written in a file, and where each leads, for the
// uses of several actions to be looked for in.
type scannedRoutes struct {
	refs    []routepkg.Ref
	targets [][]routepkg.Target // of each ref, nil where it is not followed
	parsed  *parser.ParseResult // the file's, once it was asked for
}

func (u *actionUses) scanRoutes(file string, ef *entryFile) *scannedRoutes {
	written := routepkg.Scan(ef.text, &u.routes.Config)
	targets := make([][]routepkg.Target, len(written))

	for i := range written {
		if u.routes.Follows(file, &written[i]) {
			targets[i] = u.routes.ResolveFrom(file, &written[i])
		}
	}

	return &scannedRoutes{refs: written, targets: targets}
}

// parse is the file's parse, which a file with no route to the action does not
// need.
func (sc *scannedRoutes) parse(file string, ef *entryFile) *parser.ParseResult {
	if sc.parsed == nil {
		sc.parsed = snapshotParse(cfpath.ToURI(file), ef.text)
	}

	return sc.parsed
}

// newActionUses is nil where file is no controller of a framework whose routes
// are followed.
func (s *Server) newActionUses(name, file string, family []string) *actionUses {
	r := s.routeResolver()
	if r == nil || r.Config.PerApplication && routepkg.Section(file) == "" {
		return nil
	}

	return &actionUses{srv: s, routes: r, name: name, family: family}
}

func (u *actionUses) inFamily(path string) bool {
	return slices.ContainsFunc(u.family, func(f string) bool { return cfpath.SamePath(f, path) })
}

// reaches reports whether one of targets is the action, or a view it shows.
func (u *actionUses) reaches(targets []routepkg.Target) bool {
	for i := range targets {
		t := &targets[i]
		if t.Kind == routepkg.KindView {
			if slices.ContainsFunc(u.views, func(v string) bool { return cfpath.SamePath(v, t.Path) }) {
				return true
			}

			continue
		}

		if !strings.EqualFold(t.Method, u.name) {
			continue
		}

		if fn := u.srv.getResolver().HandlerAction(t.Path, t.Method); fn != nil && u.inFamily(cfpath.FromURI(string(fn.URI))) || u.inFamily(t.Path) {
			return true
		}
	}

	return false
}

// controllers are the files that may run the action: those that declare it,
// and the controllers that inherit it.
func (u *actionUses) controllers() []string {
	files := slices.Clone(u.family)

	for _, file := range u.family {
		for _, sub := range u.srv.collectTransitiveSubtypes(file, false) {
			fn := u.srv.getResolver().HandlerAction(sub, u.name)
			if fn != nil && u.inFamily(cfpath.FromURI(string(fn.URI))) && !slices.Contains(files, sub) {
				files = append(files, sub)
			}
		}
	}

	return files
}

// findViews is the views the framework shows for the action where it names
// none, by the action's name.
func (u *actionUses) findViews(controllers []string) {
	for _, file := range controllers {
		targets := u.routes.OwnAction(file, u.name)
		for i := range targets {
			t := &targets[i]

			base := strings.TrimSuffix(filepath.Base(t.Path), filepath.Ext(t.Path))
			if t.Kind == routepkg.KindView && strings.EqualFold(base, u.name) && !slices.Contains(u.views, t.Path) {
				u.views = append(u.views, t.Path)
			}
		}
	}
}

// find reads files for the uses.
func (u *actionUses) find(files, controllers []string, done <-chan struct{}) {
	u.findViews(controllers)

	for _, file := range files {
		select {
		case <-done:
			return
		default:
		}

		ef := u.srv.entryFile(file)
		if ef == nil {
			continue
		}

		u.inFile(file, ef, u.scanRoutes(file, ef), controllers)
	}
}

// inFile finds the uses in one file.
func (u *actionUses) inFile(file string, ef *entryFile, sc *scannedRoutes, controllers []string) {
	before := len(u.found)
	u.inText(file, ef, sc)

	switch strings.ToLower(filepath.Base(file)) {
	case "routes.cfm":
		u.inRouteFile(file, ef)
	case "router.cfc":
		u.inRouter(file, ef, u.found[before:])
	}

	if slices.ContainsFunc(controllers, func(c string) bool { return cfpath.SamePath(c, file) }) {
		for _, at := range u.routes.Config.ListedNames(ef.text, u.name) {
			u.add(file, ef, at[0], at[1], "")
		}
	}
}

// routeCounts is how many routes each file has to the functions named, which
// file declares: by the file, then the lowercased name. known is asked which
// files need not be read.
func (s *Server) routeCounts(names []string, file string, also map[string][]string, known func(string) bool, done <-chan struct{}) map[string]map[string]int {
	uses := make([]*actionUses, 0, len(names))
	controllers := make([][]string, 0, len(names))

	for _, name := range names {
		u := s.newActionUses(name, file, append([]string{file}, also[strings.ToLower(name)]...))
		if u == nil {
			return nil
		}

		runs := u.controllers()
		u.findViews(runs)

		uses, controllers = append(uses, u), append(controllers, runs)
	}

	counts := map[string]map[string]int{}

	for _, path := range cfpath.CollectCFML(s.refsFS(), s.searchRootsFor(file)) {
		select {
		case <-done:
			return counts
		default:
		}

		if known(path) {
			continue
		}

		ef := s.entryFile(path)
		if ef == nil || len(uses) == 0 {
			continue
		}

		sc := uses[0].scanRoutes(path, ef)

		for i, u := range uses {
			u.found = u.found[:0]
			u.inFile(path, ef, sc, controllers[i])

			slices.SortFunc(u.found, func(a, b routeUse) int { return a.at - b.at })

			if n := len(slices.CompactFunc(u.found, func(a, b routeUse) bool { return a.rng == b.rng })); n > 0 {
				if counts[path] == nil {
					counts[path] = map[string]int{}
				}

				counts[path][strings.ToLower(u.name)] += n
			}
		}
	}

	return counts
}

// routeEntries are the routes to the function name of file, as the calls of it
// are reported.
func (s *Server) routeEntries(name, file string, family []string, done <-chan struct{}) []refs.Entry {
	u := s.newActionUses(name, file, append([]string{file}, family...))
	if u == nil {
		return nil
	}

	var out []refs.Entry

	runs := u.controllers()
	u.findViews(runs)

	for _, path := range cfpath.CollectCFML(s.refsFS(), s.searchRootsFor(file)) {
		select {
		case <-done:
			return out
		default:
		}

		ef := s.entryFile(path)
		if ef == nil {
			continue
		}

		sc := u.scanRoutes(path, ef)
		u.found = u.found[:0]
		u.inFile(path, ef, sc, runs)

		slices.SortFunc(u.found, func(a, b routeUse) int { return a.at - b.at })

		for _, use := range slices.CompactFunc(u.found, func(a, b routeUse) bool { return a.rng == b.rng }) {
			line := use.rng.Start.Line

			out = append(out, refs.Entry{
				File: path, Line: line, Function: sc.parse(path, ef).FuncScopeAt(int(line)).Name,
				Call: strings.TrimSpace(ef.lineText(line)), Resolved: true, Start: use.at, HasStart: true,
			})
		}
	}

	return out
}

func (u *actionUses) add(file string, ef *entryFile, from, to int, implied string) {
	if rng, ok := ef.spanRange(from, ef.text[from:to]); ok {
		u.found = append(u.found, routeUse{file: file, rng: rng, at: from, implied: implied})
	}
}

// inText finds the routes written in file.
func (u *actionUses) inText(file string, ef *entryFile, sc *scannedRoutes) {
	for i := range sc.refs {
		ref := &sc.refs[i]
		if !u.reaches(sc.targets[i]) || sc.parse(file, ef).InComment(ef.text, int(ref.Line), int(ref.Col)) {
			continue
		}

		from, to := int(ref.Start), int(ref.End)

		switch at, spelled := ref.ActionStart(u.name); {
		case ref.NamedRoute:
			had := len(u.found)
			u.add(file, ef, from, to, "")

			for k := range u.found[had:] {
				u.found[had+k].free = true
			}
		case spelled:
			u.add(file, ef, from+at, to, "")
		case routepkg.BesideAction(sc.refs, i, u.name):
			// The controller of a call that names the action beside it.
		default:
			u.add(file, ef, from, to, "the route '"+ref.Value+"' goes to it by default")
		}
	}
}

// inRouteFile finds the routes a config/routes.cfm draws to the action.
func (u *actionUses) inRouteFile(file string, ef *entryFile) {
	drawn := u.routes.DrawnRoutes(file)
	for i := range drawn {
		if dr := &drawn[i]; strings.EqualFold(dr.Action, u.name) && u.reaches(u.routes.Drawn(file, dr)) {
			u.addDrawn(file, ef, dr)
		}
	}
}

// inRouter finds the routes a ColdBox Router.cfc draws to the action. found are
// the uses inText has of the file, which are those that write `users.show`.
func (u *actionUses) inRouter(file string, ef *entryFile, found []routeUse) {
	drawn := routepkg.ScanDeclarativeRoutes(file, ef.text)
	for i := range drawn {
		dr := &drawn[i]
		if dr.Handler == "" || !strings.EqualFold(dr.Action, u.name) ||
			slices.ContainsFunc(found, func(use routeUse) bool { return use.at >= dr.Start && use.at < dr.End }) {
			continue
		}

		if u.reaches(u.routes.ResolveFrom(file, &routepkg.Ref{Value: dr.Handler + "." + dr.Action, Name: "to"})) {
			u.addDrawn(file, ef, dr)
		}
	}
}

// addDrawn adds the use a route file makes of the action in drawing dr: its
// name, or the name of the call that leaves it out.
func (u *actionUses) addDrawn(file string, ef *entryFile, dr *routepkg.DeclarativeRoute) {
	if dr.End > len(ef.text) || dr.End <= dr.Start {
		return
	}

	if dr.ActionAt > 0 {
		u.add(file, ef, dr.ActionAt, dr.ActionAt+len(dr.Action), "")

		return
	}

	from := dr.Start
	if ef.text[from] == '.' {
		from++
	}

	had := len(u.found)
	u.add(file, ef, from, dr.Start+max(1, strings.IndexByte(ef.text[dr.Start:dr.End], '(')), "a route of the application is drawn to it by that name")

	if len(u.found) > had {
		u.found[had].drawn = dr
	}
}

// redraw is the edits by which a route file draws use's route to renamed, or
// nil where it cannot be told how.
func (u *actionUses) redraw(use *routeUse, renamed string) []protocol.TextEdit {
	ef := u.srv.entryFile(use.file)
	if ef == nil || use.drawn == nil {
		return nil
	}

	edits, _ := routepkg.Redraw(use.file, ef.text, use.drawn, renamed)
	pos := rangePositioner(ef.text, parser.NewLineTable(ef.text))
	out := make([]protocol.TextEdit, 0, len(edits))

	for i := range edits {
		e := &edits[i]
		out = append(out, protocol.TextEdit{Range: protocol.Range{Start: pos(e.Start), End: pos(e.End)}, NewText: e.Text})
	}

	return out
}

// unfollowed is the first place a file writes the action as a route does,
// `users.show`, `users/show` or `users##show`, that find did not follow, or "":
// a URL built in a variable, a test, a view named by its path.
func (u *actionUses) unfollowed(files, controllers []string) string {
	for _, file := range files {
		ef := u.srv.entryFile(file)
		if ef == nil || lex.IndexFold(ef.text, u.name) < 0 {
			continue
		}

		var parsed *parser.ParseResult

		for _, controller := range controllers {
			section := routepkg.Section(controller)
			section = section[strings.LastIndexByte(section, '/')+1:]

			for from := 0; section != ""; {
				at := pairAt(ef.text, from, section, func(name string) bool { return strings.EqualFold(name, u.name) })
				if at < 0 {
					break
				}

				from = at + 1

				if slices.ContainsFunc(u.found, func(use routeUse) bool { return use.file == file && use.at == at }) {
					continue
				}

				if parsed == nil {
					parsed = snapshotParse(cfpath.ToURI(file), ef.text)
				}

				line := ef.lineOf(at)

				lineStart, _ := ef.table.Start(int(line))
				if col := at - lineStart; parsed.InScriptCode(ef.text, int(line), col) || parsed.InComment(ef.text, int(line), col) {
					continue
				}

				return fmt.Sprintf("%s:%d", filepath.Base(file), line+1)
			}
		}
	}

	return ""
}

// pairAt is where text next has a name isName accepts behind section and a separator of routes,
// from from, or -1. A call or a value of a variable so named is neither:
// user.save(), #user.name#, user.name.first.
func pairAt(text string, from int, section string, isName func(string) bool) int {
	for from < len(text) {
		at := lex.IndexFold(text[from:], section)
		if at < 0 {
			return -1
		}

		start := from + at
		from = start + 1

		sep := start + len(section)
		if start > 0 && (lex.IsWord(text[start-1]) || text[start-1] == '#') || sep >= len(text) {
			continue
		}

		action := sep + 1
		if strings.HasPrefix(text[sep:], "##") {
			action++
		} else if text[sep] != '.' && text[sep] != '/' {
			continue
		}

		end := action
		for end < len(text) && lex.IsWord(text[end]) {
			end++
		}

		if !isName(text[action:end]) {
			continue
		}

		next := lex.SkipSpace(text, end)
		if next < len(text) && (text[next] == '(' || text[next] == '[' || text[next] == '.' && !lex.HasPrefixFold(text[next:], ".cfm")) {
			continue
		}

		return action
	}

	return -1
}

// routeReferences are the locations of the routes to the function name that
// decl declares.
func (s *Server) routeReferences(name, file string, family []string, done <-chan struct{}) []protocol.Location {
	u := s.newActionUses(name, file, append([]string{file}, family...))
	if u == nil {
		return nil
	}

	u.find(cfpath.CollectCFML(s.refsFS(), s.searchRootsFor(file)), u.controllers(), done)

	locs := make([]protocol.Location, 0, len(u.found))
	for i := range u.found {
		locs = append(locs, protocol.Location{URI: cfpath.ToURI(u.found[i].file), Range: u.found[i].rng})
	}

	return dedupeLocations(locs)
}

// renameRoutes adds the edits for the routes to t, and returns the views to
// rename with it. It refuses where the framework reaches the action by its name
// and no text can be changed to say another.
func (s *Server) renameRoutes(t *crossFileRenameTarget, newName string, family []string, edits map[uri.URI][]protocol.TextEdit) ([]protocol.DocumentChange, error) {
	u := s.newActionUses(t.name, t.filePath, append([]string{t.filePath}, family...))
	if u == nil {
		return nil, nil
	}

	files, controllers := cfpath.CollectCFML(s.refsFS(), s.searchRootsFor(t.filePath)), u.controllers()
	u.find(files, controllers, nil)

	for i := range u.found {
		use := &u.found[i]
		if use.implied != "" {
			// One call may draw several routes to it: they have one use.
			if redrawn := u.redraw(use, newName); len(redrawn) > 0 {
				at := cfpath.ToURI(use.file)
				edits[at] = append(edits[at], redrawn...)

				continue
			}

			return nil, fmt.Errorf("cannot rename '%s': %s at %s:%d", t.name, use.implied, filepath.Base(use.file), use.rng.Start.Line+1)
		}

		if !use.free {
			at := cfpath.ToURI(use.file)
			edits[at] = append(edits[at], protocol.TextEdit{Range: use.rng, NewText: newName})
		}
	}

	if strings.EqualFold(t.name, newName) {
		return nil, nil
	}

	if at := u.unfollowed(files, controllers); at != "" {
		return nil, fmt.Errorf("cannot safely rename '%s': what may be a route to it at %s could not be followed", t.name, at)
	}

	s.mu.RLock()
	renames := s.clientRenamesFiles && s.clientDocChanges
	s.mu.RUnlock()

	moved := make([]protocol.DocumentChange, 0, len(u.views))

	var byHand []string

	for _, view := range u.views {
		to := filepath.Join(filepath.Dir(view), newName+filepath.Ext(view))
		if _, err := s.refsFS().Stat(to); err == nil {
			return nil, fmt.Errorf("cannot rename '%s': its view would become %s, which exists", t.name, filepath.Base(to))
		}

		if !renames {
			byHand = append(byHand, filepath.Base(filepath.Dir(view))+"/"+filepath.Base(view)+" to "+filepath.Base(to))

			continue
		}

		moved = append(moved, &protocol.RenameFile{Kind: "rename", OldURI: cfpath.ToURI(view), NewURI: cfpath.ToURI(to)})
	}

	if len(byHand) > 0 {
		s.notifyWarning(context.Background(), "This editor does not rename files for a server. Rename the view of '"+newName+"' yourself: "+strings.Join(byHand, ", "))
	}

	return moved, nil
}

// routedFuncAt is the action the route at the cursor leads to, and where the
// route spells its name, as offsets: from equals to where it does not.
func (s *Server) routedFuncAt(file, content string, line, char int) (def *parser.FunctionDef, from, to int) {
	r := s.routeResolver()
	if r == nil {
		return nil, 0, 0
	}

	cursor := parser.PositionToOffset(content, line, char)

	var (
		targets  []routepkg.Target
		ref      routepkg.Ref
		hasRef   bool
		drawnHit *routepkg.DeclarativeRoute
	)

	if rf, ok := s.routeAtPosition(content, line, char); ok && r.Follows(file, &rf) {
		ref = rf
		hasRef = true
		targets = r.ResolveFrom(file, &ref)
	} else if dr := drawnAt(r.DrawnRoutes(file), content, cursor); dr != nil {
		drawnHit = dr
		targets = r.Drawn(file, dr)
	}

	var ctrl *routepkg.Target

	for i := range targets {
		t := &targets[i]
		if t.Kind != routepkg.KindController {
			continue
		}

		if def != nil {
			return nil, 0, 0 // several, and which one is not known
		}

		ctrl = t
		def = s.getResolver().HandlerAction(t.Path, t.Method)
	}

	if def == nil || frameworkapi.IsStubURI(string(def.URI)) {
		return nil, 0, 0
	}

	if hasRef && !ref.NamedRoute && ctrl != nil {
		if at, spelled := ref.ActionStart(ctrl.Method); spelled {
			from = cursor - char + int(ref.Col) + at
			to = cursor - char + int(ref.Col) + len(ref.Value)
		}
	} else if drawnHit != nil && drawnHit.ActionAt > 0 {
		from, to = drawnHit.ActionAt, drawnHit.ActionAt+len(drawnHit.Action)
	}

	return def, from, to
}

// drawnAt is the one route the innermost call around the string at cursor
// draws, or nil: resources( "users" ) draws several.
func drawnAt(drawn []routepkg.DeclarativeRoute, content string, cursor int) *routepkg.DeclarativeRoute {
	var found *routepkg.DeclarativeRoute

	several := false

	for i := range drawn {
		dr := &drawn[i]
		if cursor < dr.Start || cursor > dr.End || dr.End > len(content) || !inString(content, dr.Start, cursor) {
			continue
		}

		switch {
		case found == nil || dr.Start > found.Start:
			found, several = dr, false
		case dr.Start == found.Start:
			several = true
		}
	}

	if several {
		return nil
	}

	return found
}

// inString reports whether cursor is in a string of content, read from from.
func inString(content string, from, cursor int) bool {
	for i := from; i < cursor && i < len(content); {
		next := parser.SkipOpaque(content, i)
		if next <= i {
			i++

			continue
		}

		if cursor < next {
			return content[i] == '"' || content[i] == '\''
		}

		i = next
	}

	return false
}

// drawnDefinitions is where the route drawn at the cursor in a
// config/routes.cfm leads: its action and view, or for one call that draws
// several, resources( "users" ), the controller.
func (s *Server) drawnDefinitions(file, content string, line, char int) []protocol.Location {
	r := s.routeResolver()
	if r == nil {
		return nil
	}

	var (
		drawn  = r.DrawnRoutes(file)
		cursor = parser.PositionToOffset(content, line, char)
		locs   []protocol.Location
	)

	if dr := drawnAt(drawn, content, cursor); dr != nil {
		return s.targetLocations(r.Drawn(file, dr))
	}

	start := -1

	for i := range drawn {
		dr := &drawn[i]
		if cursor < dr.Start || cursor > dr.End || dr.Start < start || !inString(content, dr.Start, cursor) {
			continue
		}

		if dr.Start > start {
			start, locs = dr.Start, nil
		}

		targets := r.Drawn(file, dr)
		for k := range targets {
			if targets[k].Kind == routepkg.KindController {
				locs = append(locs, protocol.Location{URI: cfpath.ToURI(targets[k].Path)})
			}
		}
	}

	return dedupeLocations(locs)
}
