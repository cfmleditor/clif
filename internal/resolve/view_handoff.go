package resolve

import (
	"io/fs"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/vfs"
)

// A ColdBox view reads the prc its handler action filled: comments.index sets
// prc.comments, calls event.setView( "comments/index" ), and views/comments/
// index.cfm loops over prc.comments. The view names no type for prc.X, and the
// handler that renders it is named nowhere in the view.
//
// The handoff is the setView call. For a view at <module>/views/<name>.cfm,
// every action in <module>/handlers that calls setView with the literal name
// renders it, and prc.X holds what each of those actions last assigned it
// before the call, typed in the handler with the handler's own rules. It is an
// answer only when every rendering action assigns prc.X and they agree: an
// action that does not leaves it to a pre-handler, an interceptor or a layout,
// none of which the view can see.
//
// A view no setView names (a partial rendered by renderView, a pager, a
// sidebar) has no handoff, and its prc stays unknown.

// handoffAction is one handler action that renders a view, directly or
// through the views that render it as a partial.
type handoffAction struct {
	handler, name  string   // the handler's path and the action's name
	leaf           string   // the subclass whose literals gave the view its name, or "" for a literal one
	start, setView int      // the lines the action starts on and renders on
	content        string   // the handler's source
	from, to       int      // the action's source up to the render call: its offsets in content
	through        []string // the views between the action and this one, which must not assign the prc member
}

// handlerAction is where a function of a handler is written: its name, its
// first byte, and where its parameters (or a <cffunction>'s body) open. A
// render after that and before the next one's is the action's.
type handlerAction struct {
	name        string
	start, open int
}

// handlerActions is the handler's functions the parse found (spans, its
// FunctionSpans), in the order written: its methods and the named functions
// nested in them, in either syntax. A function assigned to a name is a value
// and not an action.
func handlerActions(spans []parser.FunctionSpan) []handlerAction {
	actions := make([]handlerAction, 0, len(spans))

	for i := range spans {
		s := &spans[i]

		switch {
		case s.Kind == parser.FunctionTag && s.Body >= 0:
			actions = append(actions, handlerAction{name: s.Name, start: s.Start, open: s.Body})
		case (s.Kind == parser.FunctionDeclared || s.Kind == parser.FunctionNested) && s.Params >= 0:
			actions = append(actions, handlerAction{name: s.Name, start: s.Start, open: s.Params})
		default:
		}
	}

	return actions
}

// handoffIndex is every module's handler actions by the view each renders,
// built once for the life of the resolver, as startupCache is, which the
// server drops wherever a path answer may have gone stale. Per index
// generation was tried and rebuilt it all the time, since lazy indexing moves
// the generation during a scan; reading every handler per call made a
// ContentBox scan 60% slower.
type handoffIndex struct {
	modules map[string]map[string]renderers // module dir → lowercased view name → what renders it
}

// renderers is what renders one view: handler actions, and parent views.
type renderers struct {
	actions []handoffAction
	parents []parentView
}

type parentView struct{ name, file string }

// viewActions are the handler actions that render the view at path, or nil.
func (r *Resolver) viewActions(path string) []handoffAction {
	slash := filepath.ToSlash(path)

	before, after, found := strings.CutLast(slash, "/views/")
	if !found || !strings.EqualFold(filepath.Ext(path), ".cfm") {
		return nil
	}

	module := filepath.FromSlash(before)
	view := strings.ToLower(strings.TrimSuffix(after, filepath.Ext(after)))

	r.mu.RLock()
	byView, ok := r.handoffs.modules[module]
	r.mu.RUnlock()

	if !ok {
		byView = r.moduleActions(module)

		r.mu.Lock()
		if r.handoffs.modules == nil {
			r.handoffs.modules = make(map[string]map[string]renderers)
		}

		r.handoffs.modules[module] = byView
		r.mu.Unlock()
	}

	return expandPartials(byView, view, nil)
}

// expandPartials is the actions rendering view: its own, and those of every
// view that renders it as a partial, since prc is the request's and a partial
// reads what its parent's action left there.
func expandPartials(byView map[string]renderers, view string, seen []string) []handoffAction {
	if len(seen) > 4 || slices.Contains(seen, view) {
		return nil
	}

	entry := byView[view]
	out := slices.Clone(entry.actions)

	for _, parent := range entry.parents {
		inherited := expandPartials(byView, parent.name, append(slices.Clone(seen), view))
		for i := range inherited {
			a := inherited[i]
			a.through = append(slices.Clone(a.through), parent.file)
			out = append(out, a)
		}
	}

	return out
}

// moduleActions is what renders each view of module, by its name lowercased:
// every literal setView, view() or renderView() in its handlers, and every
// literal view() or renderView() in its views. A call naming another module
// renders that module's view and is not this one's.
func (r *Resolver) moduleActions(dir string) map[string]renderers {
	out := map[string]renderers{}
	name := strings.ToLower(filepath.Base(dir))

	for _, handler := range r.moduleFiles(dir, "handlers", ".cfc") {
		content, err := vfs.ReadString(r.fs(), handler)
		if err != nil {
			continue
		}

		// The actions and line breaks of the handler, found once: each render
		// used to search everything above it for its action and count lines
		// from the top, quadratic in the handler's length.
		actions := handlerActions(r.functionSpansOf(handler, content))
		renders := r.viewRendersIn(handler, content, name)
		lines := parser.NewLineTable(content)
		actionBefore := func(at int) *handlerAction {
			i := sort.Search(len(actions), func(i int) bool { return actions[i].open > at })
			if i == 0 {
				return nil
			}

			return &actions[i-1]
		}

		// The computed renders first, then the literal ones, as the two
		// expressions that found them were run.
		for _, render := range renders {
			last := actionBefore(render.at)
			if render.variable == "" || last == nil {
				continue
			}

			for _, leaf := range r.leafSubclasses(handler) {
				lit := r.leafLiteral(leaf, handler, render.variable)
				if lit == "" {
					continue
				}

				view := strings.ToLower(lit + render.rest)
				entry := out[view]
				entry.actions = append(entry.actions, handoffAction{
					handler: handler,
					leaf:    leaf,
					name:    last.name,
					start:   lines.LineOf(last.start),
					setView: lines.LineOf(render.at),
					content: content,
					from:    last.start,
					to:      render.at,
				})
				out[view] = entry
			}
		}

		for _, render := range renders {
			last := actionBefore(render.at)
			if render.view == "" || last == nil {
				continue
			}

			entry := out[render.view]
			entry.actions = append(entry.actions, handoffAction{
				handler: handler,
				name:    last.name,
				start:   lines.LineOf(last.start),
				setView: lines.LineOf(render.at),
				content: content,
				from:    last.start,
				to:      render.at,
			})
			out[render.view] = entry
		}
	}

	views := filepath.Join(dir, "views")

	for _, file := range r.moduleFiles(dir, "views", ".cfm") {
		text, err := r.readText(file)
		if err != nil {
			continue
		}

		rel, err := filepath.Rel(views, file)
		if err != nil {
			continue
		}

		parent := strings.ToLower(strings.TrimSuffix(filepath.ToSlash(rel), filepath.Ext(rel)))

		for _, render := range r.viewRendersIn(file, text, name) {
			if render.view == "" {
				continue
			}

			entry := out[render.view]
			entry.parents = append(entry.parents, parentView{name: parent, file: file})
			out[render.view] = entry
		}
	}

	return out
}

// viewRender is one setView, view() or renderView() call naming its view by
// a literal: the view lowercased, without a leading slash, or, for a view
// named from a variable a subclass sets, that variable and what follows it.
// ContentBox's base handler renders "#variables.handler#/indexTable", handler
// being "pages" in one subclass and "entries" in another.
type viewRender struct {
	at             int // the offset of the call's name
	view           string
	variable, rest string
}

// viewRendersIn is viewRenders of file, which holds content, from its plain
// parse; a file that never writes "view" has none and is not parsed for them.
func (r *Resolver) viewRendersIn(file, content, module string) []viewRender {
	if !mentions(content, "view") {
		return nil
	}

	return viewRenders(r.plainParseOf(file, content), module)
}

// viewRenders are the setView, view() and renderView() calls the parse pr
// recorded (ColdBox 7 renamed the second the first: an action calls it to
// render a viewlet it returns, and a view to render a partial) that render a
// view of the module named module: the view their first argument names,
// positionally or as view =, when module = names no other module. The calls
// are the parse's, so one in a comment renders nothing.
func viewRenders(pr *parser.ParseResult, module string) []viewRender {
	var out []viewRender

	for _, call := range parsedCalls(pr, viewRenderNames...) {
		pieces := call.pieces()

		lit, ok := soleString(firstArgValue(pieces, "view"))
		if !ok {
			continue
		}

		if mod, named := soleString(namedArgValue(pieces, "module")); named && !strings.EqualFold(mod, module) {
			continue
		}

		if view := strings.TrimPrefix(lit, "/"); view != "" && isViewPath(view) {
			out = append(out, viewRender{at: call.name().Offset, view: strings.ToLower(view)})
		} else if variable, rest, computed := computedView(lit); computed {
			out = append(out, viewRender{at: call.name().Offset, variable: variable, rest: rest})
		}
	}

	return out
}

// computedView reads `#variables.X#/rest`: X, and rest from its slash.
func computedView(lit string) (variable, rest string, ok bool) {
	const prefix = "#variables."
	if !lex.HasPrefixFold(lit, prefix) {
		return "", "", false
	}

	variable, rest, found := strings.Cut(lit[len(prefix):], "#")
	if !found || variable == "" || !strings.HasPrefix(rest, "/") || !isViewPath(rest) {
		return "", "", false
	}

	for i := range len(variable) {
		if !lex.IsWord(variable[i]) {
			return "", "", false
		}
	}

	return variable, rest, true
}

// isViewPath reports whether s is all word characters, dots, slashes and
// dashes.
func isViewPath(s string) bool {
	for i := range len(s) {
		if c := s[i]; !lex.IsWord(c) && c != '.' && c != '/' && c != '-' {
			return false
		}
	}

	return true
}

// moduleFiles are the files with extension ext under module/sub.
func (r *Resolver) moduleFiles(module, sub, ext string) []string {
	dir := filepath.Join(module, sub)

	var out []string

	_ = r.fs().Walk(dir, func(p string, info fs.FileInfo, err error) error {
		if err != nil {
			return nil //nolint:nilerr // a directory that cannot be read has no handlers to offer
		}

		if !info.IsDir() && strings.EqualFold(filepath.Ext(p), ext) && len(out) < 2048 {
			out = append(out, p)
		}

		return nil
	})

	return out
}

// ScanParse is file, holding content, parsed as a batch scan parses it
// (BatchSpec). It is the parse the argument inference of the file's callers
// reads (handlerParse, in the view for the file's own application), and when
// that view already holds it the scan takes it rather than parsing again: a
// scan parsed each file once for itself and again as a caller of what it
// calls, with options that differed only in what the second left out. The
// scan's own parse is not kept for later: kept for every file it cost Lucee
// 18% more memory, for the share of files a caller's inference never asks.
// A parse held for other text, as when the file changed since, is not used.
func (r *Resolver) ScanParse(file, content string) *parser.ParseResult {
	key := pathKey(file)
	if pr, ok := r.forCaller(filepath.Dir(file)).cachedHandlerParse(key); ok && pr.Content == content {
		return pr
	}

	// Push onto handlerParsing so a self-referential lookup during ScanParse
	// sees the same reentrant plain parse that handlerParse produces, whether
	// or not handlerCache already held file.
	frame, reentered := enterHandlerParse(key)
	if reentered {
		source := r.sourceInfo(file)

		return source.plainParse(file)
	}

	defer leaveHandlerParse(frame)

	return r.ParseFile(file, content, BatchSpec())
}

// handlerParse is a handler parsed as a scan parses it (BatchSpec, the same
// options ScanParse uses), once for the life of the resolver, as handoffIndex
// is.
func (r *Resolver) handlerParse(path string) *parser.ParseResult {
	key := pathKey(path)

	if pr, ok := r.cachedHandlerParse(key); ok {
		return pr
	}

	// Another worker parsing the file now has the answer this one would make;
	// it waits for that parse rather than making its own (handler_flight.go).
	flight, mine := r.joinHandlerFlight(key)
	if !mine {
		if flight != nil {
			return flight.pr
		}

		pr, _ := r.parseHandler(path, key)

		return pr
	}

	defer flight.land(r, key)

	if pr, ok := r.cachedHandlerParse(key); ok {
		flight.pr, flight.ok = pr, true

		return pr
	}

	pr, cached := r.parseHandler(path, key)
	flight.pr, flight.ok = pr, cached

	return pr
}

// cachedHandlerParse is key's parse, if the resolver holds it.
func (r *Resolver) cachedHandlerParse(key string) (*parser.ParseResult, bool) {
	r.mu.RLock()
	pr, ok := r.handlerCache[key]
	r.mu.RUnlock()

	return pr, ok
}

// parseHandler parses path, keyed key, for handlerParse, and reports whether
// the parse was kept: a parse that met an unfinished outer file, or the plain
// parse a goroutine already parsing the file gets, is not.
func (r *Resolver) parseHandler(path, key string) (*parser.ParseResult, bool) {
	frame, reentered := enterHandlerParse(key)
	if reentered {
		source := r.sourceInfo(path)

		return source.plainParse(path), false
	}

	defer leaveHandlerParse(frame)

	epoch := r.PathEpoch()

	handlerParses.Add(1)

	content, err := r.readText(path)
	if err != nil {
		return nil, false
	}

	pr := r.ParseFile(path, content, BatchSpec())

	// A parse that read an unfinished outer file is that caller's answer, not
	// this file's (handler_reentry.go).
	if frame.borrowed {
		return pr, false
	}

	r.mu.Lock()
	if r.pathCacheEpoch != epoch {
		r.mu.Unlock()

		return pr, false
	}

	// A batch run inferring arguments keeps every caller it parsed; a resolver
	// whose files change under it (the editor's) holds 512 at most.
	if r.handlerCache == nil || len(r.handlerCache) >= 512 && (len(r.InferArgsFiles) == 0 || r.IndexTracksFiles) {
		r.handlerCache = make(map[string]*parser.ParseResult)
	}

	r.handlerCache[key] = pr
	r.mu.Unlock()

	return pr, true
}

// viewPrc is the component prc.X holds in the view pr when every handler
// action rendering it agrees, or "".
func (r *Resolver) viewPrc(variable, funcName string, pr *parser.ParseResult, tr *callTrace) string {
	name, ok := prcMember(variable)
	if !ok {
		return ""
	}

	actions := r.viewActions(fileuri.Path(pr.URI))
	if len(actions) == 0 {
		return ""
	}

	answer := ""

	for i := range actions {
		a := &actions[i]
		if r.throughAssigns(a.through, name) {
			return ""
		}

		hpr := r.handlerParse(a.handler)
		if hpr == nil {
			return ""
		}

		// An action that never assigns prc.X answers nothing here: prc is
		// its argument, and recordReceiver gives an argument's member only
		// the assignments the function makes to it.
		comp := r.perLeaf(a, func(leaf string) string {
			comp, _ := r.receiverComponentD("prc."+name, conv.Uint32(a.setView), a.name, funcName, hpr, filepath.Dir(a.handler), nil, lookupCtx{leaf: leaf})
			if strings.HasPrefix(comp, "$") {
				return ""
			}

			return comp
		})
		if comp == "" {
			return ""
		}

		comp = r.pathsOf(comp, filepath.Dir(a.handler))

		if answer != "" && !cfpath.SamePath(answer, comp) {
			return ""
		}

		answer = comp
	}

	tr.addf("%q is what %d handler action(s) rendering this view assign it: %q", variable, len(actions), answer)

	return answer
}

// viewPrcElement is the element of the collection prc.X holds in the view pr,
// when every handler action rendering it agrees, or "".
func (r *Resolver) viewPrcElement(name string, pr *parser.ParseResult, depth int) string {
	actions := r.viewActions(fileuri.Path(pr.URI))
	if len(actions) == 0 {
		return ""
	}

	answer := ""

	for i := range actions {
		a := &actions[i]
		if r.throughAssigns(a.through, name) {
			return ""
		}

		rhs, ok := r.lastPrcAssignment(a, name)
		if !ok {
			return ""
		}

		hpr := r.handlerParse(a.handler)
		if hpr == nil {
			return ""
		}

		element := r.perLeaf(a, func(leaf string) string {
			return r.elementOf(rhs, a.setView, a.start, a.name, hpr, filepath.Dir(a.handler), depth+1, leaf)
		})
		if element == "" || answer != "" && answer != element {
			return ""
		}

		answer = element
	}

	return answer
}

// throughAssigns reports whether a view between an action and the partial
// it reaches assigns prc.name itself, so that the action's value is not the
// one the partial reads.
func (r *Resolver) throughAssigns(views []string, name string) bool {
	if len(views) == 0 {
		return false
	}

	for _, v := range views {
		text, err := r.readText(v)
		if err != nil || mentions(text, "prc."+name) && len(writesTo(r.assignmentsIn(v, text), "prc."+name, writeRule{qualified: true})) > 0 {
			return true
		}
	}

	return false
}

// prcMember is X for a receiver written prc.X.
func prcMember(variable string) (string, bool) {
	scope, name, ok := strings.Cut(variable, ".")
	if !ok || !strings.EqualFold(scope, "prc") || name == "" || strings.ContainsAny(name, ".[") {
		return "", false
	}

	return name, true
}

// lastPrcAssignment is the right-hand side of the last `prc.name = …` in the
// action a up to its render, when it is written on one line.
func (r *Resolver) lastPrcAssignment(a *handoffAction, name string) (string, bool) {
	if !mentions(a.content[a.from:a.to], "prc."+name) {
		return "", false
	}

	rhs, _, ok := lastMemberWrite(a.content, between(r.assignmentsIn(a.handler, a.content), a.from, a.to), "prc", name)

	return rhs, ok
}

// lastMemberWrite is the value of the last statement in writes, read from
// content, that assigns container.name (or arguments.container.name), and
// the line it is on. The value is written on one line, as a <cfset> or a
// script statement; one that runs on is not read.
func lastMemberWrite(content string, writes []parser.Assignment, container, name string) (string, int, bool) {
	var last *parser.Assignment

	for _, w := range writesTo(writes, container+"."+name, writeRule{scopes: []string{"arguments"}}) {
		if w.StartsStatement() {
			last = w
		}
	}

	if last == nil {
		return "", 0, false
	}

	value := last.ValueText(content)
	if value == "" || strings.ContainsAny(value, "\r\n") {
		return "", 0, false
	}

	return value, last.Line, true
}

// pathsOf is comp with each alternative (a|b) replaced by its file where one
// resolves: ComponentPath answers for one component, and handed a list would
// answer for its first.
func (r *Resolver) pathsOf(comp, baseDir string) string {
	if !strings.Contains(comp, "|") {
		if p := r.ComponentPath(comp, baseDir); p != "" {
			return p
		}

		return comp
	}

	var alts []string

	for alt := range strings.SplitSeq(comp, "|") {
		if p := r.ComponentPath(alt, baseDir); p != "" {
			alt = p
		}

		alts = append(alts, alt)
	}

	return strings.Join(alts, "|")
}

// perLeaf is what f answers for the action a. A leaf-less action of a handler
// that has subclasses (a literal view name its base renders) is asked as it is
// first, and when that gives nothing, once per leaf subclass: the answer is the
// union of theirs as alternatives, and only when every leaf gives one, since a
// leaf that does not leaves the value to something the view cannot see.
func (r *Resolver) perLeaf(a *handoffAction, f func(leaf string) string) string {
	if answer := f(a.leaf); answer != "" || a.leaf != "" {
		return answer
	}

	leaves := r.leafSubclasses(a.handler)
	if len(leaves) == 0 {
		return ""
	}

	var union []string

	for _, leaf := range leaves {
		answer := f(leaf)
		if answer == "" {
			return ""
		}

		for alt := range strings.SplitSeq(answer, "|") {
			if !lex.ContainsFold(union, alt) {
				union = append(union, alt)
			}
		}
	}

	return strings.Join(union, "|")
}
