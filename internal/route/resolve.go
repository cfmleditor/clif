package route

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"
)

// Lookups are the questions resolution asks about the workspace. They are hooks
// rather than a dependency on internal/resolve and internal/index, because this
// package is used from the code-map builder, from the LSP handlers and from
// tests, and each has a different idea of what "the workspace" is.
type Lookups struct {
	// ComponentPath turns a dot-path into an absolute .cfc path, or "", looked
	// for from dir, or from the workspace root when dir is "".
	ComponentPath func(component, dir string) string

	// HasMethod reports whether the component file declares the method. Matching
	// must be case-insensitive.
	HasMethod func(cfcPath, method string) bool

	// DirExists reports whether a slash-separated path, relative to the workspace
	// root, is a directory.
	DirExists func(rel string) bool

	// FindFile returns the absolute path of a slash-separated file relative to the
	// workspace root, or "".
	FindFile func(rel string) string

	// ModuleDirs are the absolute folders of the framework's modules called
	// name, the nearest to the file near first. Nil where there are none.
	ModuleDirs func(name, near string) []string

	// EntryPoint is the folders of the modules whose URLs start with route's
	// first segments, `cbadmin.menus.edit`, and the event after them. Nil
	// where there are none.
	EntryPoint func(segs []string, near string) (dirs []string, event string)

	// NamedRoutes is the routes the file at path, an application's
	// config/routes.cfm, declares. Nil where they are not read.
	NamedRoutes func(path string) []DeclarativeRoute

	// DefaultSubsystem is the subsystem an FW/1 action belongs to where it
	// names none, of the application in dir, or "". Nil where it is not read.
	DefaultSubsystem func(dir string) string
}

// Resolver applies a Config to routes.
type Resolver struct {
	Config  Config
	Lookups Lookups

	// Roots are the directories the lookups' relative paths are looked for in.
	Roots []string

	// prefix is what a component's dot-path has before it (see in).
	prefix string
}

// ResolveFrom is Resolve for a route written in file.
//
// A preset's rules describe one application, and a workspace may hold several,
// or an application's modules, each with its own controllers and views. Which
// folder they are in is not written anywhere, so each folder above the file is
// tried, the nearest first, and the first that has the target is the
// application's. A project's own rules are written from its root and mean the
// same wherever the route is.
//
// There, a function that shows a view names no controller: setView( "main/index" )
// does not call main.index().
func (r *Resolver) ResolveFrom(file string, ref *Ref) []Target {
	return r.resolveNamed(file, r.Named(file, ref))
}

// Named is ref with the whole route in Value, as the rules read it: the
// controller an argument beside it names, or the one the file belongs to, and
// the default action where a convention leaves them out. Value is empty where
// the controller is not known.
func (r *Resolver) Named(file string, ref *Ref) *Ref {
	if !r.Config.PerApplication || !r.Config.ControllerActions && !r.Config.Subsystems {
		return ref
	}

	if ref.NamedRoute {
		return ref
	}

	named := *ref
	named.Route = ""

	if ref.Route != "" {
		named.Value = ref.Route
	}

	action := ref.Source != SourceFunctionArg || !NamesView(ref.Name)
	at := strings.TrimSpace(named.Value)

	switch {
	case r.Config.Subsystems && action && strings.Contains(at, ":"):
		subsystem, of, _ := strings.Cut(at, ":")
		if of != "" && !strings.Contains(of, ".") {
			of += ".default"
		}

		at = strings.TrimPrefix(subsystem+"."+of, ".")
	case r.Config.ControllerActions && !action && ref.Route == "":
		if strings.HasPrefix(at, "/") {
			at = at[1:]
		} else if at != "" {
			at = "." + at
		}
	}

	if strings.HasPrefix(at, ".") {
		if own := Section(file); own != "" {
			at = own + "/" + at[1:]
		} else {
			at = ""
		}
	}

	named.Value = at

	return &named
}

// Section is the controller file belongs to, `admin/orders`: a controller's
// own, or that of the folder a view is in, below the innermost controllers,
// ColdBox's handlers, or views folder.
func Section(file string) string {
	segs := strings.Split(filepath.ToSlash(file), "/")

	for i := len(segs) - 2; i >= 0; i-- {
		below := segs[i+1:]

		switch strings.ToLower(segs[i]) {
		case "views":
			return strings.Join(below[:len(below)-1], "/")
		case "controllers", "handlers":
			name := below[len(below)-1]
			below[len(below)-1] = name[:len(name)-len(filepath.Ext(name))]

			return strings.Join(below, "/")
		}
	}

	return ""
}

// resolveNamed is ResolveFrom for a ref whose Value is the whole route.
func (r *Resolver) resolveNamed(file string, ref *Ref) []Target {
	if ref.NamedRoute {
		return r.byName(file, ref)
	}

	if dirs, event := r.Module(file, ref.Value); len(dirs) > 0 {
		return r.inModule(dirs, event, ref)
	}

	dirs, root := r.applications(file)
	app := r

	if r.namesView(ref) {
		views := *r
		views.Config.Controllers = nil
		views.Config.Views = ViewRulesOf(ref.Name, r.Config.Views)
		r = &views

		// Of a module only the running application knows, the file's own is the
		// likeliest.
		if ref.Module != "" && ref.Module != ComputedModule {
			return r.inDirs(r.ViewModule(file, ref), ref.Value)
		}
	}

	for _, dir := range dirs {
		if ts := r.in(dir, root).Resolve(ref.Value); len(ts) > 0 {
			return ts
		}
	}

	if ts := r.Resolve(ref.Value); len(ts) > 0 {
		return ts
	}

	if ts := r.inDefaultSubsystem(ref.Value, append(dirs, root), root); len(ts) > 0 {
		return ts
	}

	return app.inDirs(app.EntryPoint(file, ref))
}

// inDefaultSubsystem is the targets of an FW/1 action that names no subsystem
// and is not of the file's own, `cArch.list` in admin/common/layouts: it is one
// of the subsystem the application, in the nearest of dirs, says.
func (r *Resolver) inDefaultSubsystem(value string, dirs []string, root string) []Target {
	if !r.Config.Subsystems || r.Lookups.DefaultSubsystem == nil || len(Split(value)) > 2 {
		return nil
	}

	for _, dir := range dirs {
		if dir == "" {
			continue
		}

		subsystem := r.Lookups.DefaultSubsystem(dir)
		if subsystem == "" {
			continue
		}

		if dir != root {
			r = r.in(dir, root)
		}

		return r.Resolve(subsystem + "." + value)
	}

	return nil
}

// NamedRoutes is the routes of the application file is in, those its
// config/routes.cfm declares, and the folder that is in. The nearest one above
// the file is the application's.
func (r *Resolver) NamedRoutes(file string) (routes []DeclarativeRoute, dir string) {
	if !r.Config.ControllerActions || r.Lookups.NamedRoutes == nil || r.Lookups.FindFile == nil {
		return nil, ""
	}

	dirs, root := r.applications(file)
	for _, dir := range dirs {
		if path := r.in(dir, root).Lookups.FindFile(routesFile); path != "" {
			return r.Lookups.NamedRoutes(path), dir
		}
	}

	if path := r.Lookups.FindFile(routesFile); path != "" {
		return r.Lookups.NamedRoutes(path), ""
	}

	return nil, ""
}

const routesFile = "config/routes.cfm"

// byName is the targets of a route called by its name. The verb says which of
// the routes that share it: `user` shows, updates and deletes one. Of those
// that share the verb too, the first is Wheels' choice where their URLs are
// alike, and what the call is given decides where they are not: each of them
// is a target.
func (r *Resolver) byName(file string, ref *Ref) []Target {
	routes, dir := r.NamedRoutes(file)
	alike := make([]*DeclarativeRoute, 0, 4)

	for i := range routes {
		if strings.EqualFold(routes[i].Name, ref.Value) {
			alike = append(alike, &routes[i])
		}
	}

	if ofVerb := slices.DeleteFunc(slices.Clone(alike), func(dr *DeclarativeRoute) bool { return dr.Method != ref.Verb }); len(ofVerb) > 0 {
		alike = ofVerb
	}

	var out []Target

	seen := map[string]bool{}

	for _, dr := range alike {
		url, action := dr.Method+" "+dr.Pattern, strings.ReplaceAll(dr.Handler, ".", "/")+"/"+dr.Action
		if seen[url] || seen[strings.ToLower(action)] {
			continue
		}

		seen[url], seen[strings.ToLower(action)] = true, true

		out = append(out, r.drawnIn(dir, r.rootOf(file), action)...)
	}

	return out
}

// drawnIn is the targets of action, `admin/users/show`, in the application in
// dir, or in the workspace's root: the controllers are beside config/, or
// since Wheels 3 in app/.
func (r *Resolver) drawnIn(dir, root, action string) []Target {
	if ts := r.in(filepath.Join(cmp.Or(dir, root), "app"), root).Resolve(action); len(ts) > 0 {
		return ts
	}

	if dir != "" {
		r = r.in(dir, root)
	}

	return r.Resolve(action)
}

// DrawnRoutes is the routes file draws, where it is an application's
// config/routes.cfm.
func (r *Resolver) DrawnRoutes(file string) []DeclarativeRoute {
	if !r.Config.ControllerActions || r.Lookups.NamedRoutes == nil || !strings.HasSuffix(strings.ToLower(filepath.ToSlash(file)), "/"+routesFile) {
		return nil
	}

	return r.Lookups.NamedRoutes(file)
}

// Drawn is the targets of a route that file draws.
func (r *Resolver) Drawn(file string, dr *DeclarativeRoute) []Target {
	dir, root := filepath.Dir(filepath.Dir(file)), r.rootOf(file)
	if root == "" || filepath.Clean(dir) == filepath.Clean(root) {
		dir = ""
	}

	return r.drawnIn(dir, root, strings.ReplaceAll(dr.Handler, ".", "/")+"/"+dr.Action)
}

// OwnAction is the targets of action in the controller file is: its method,
// and the view a preset's framework shows for it.
func (r *Resolver) OwnAction(file, action string) []Target {
	own := Section(file)
	if !r.Config.PerApplication || own == "" {
		return nil
	}

	return r.resolveNamed(file, &Ref{Value: own + "/" + action})
}

// ViewRulesOf is the rules for the views a function shows: a partial's file
// starts with an underscore, and no other view's does.
func ViewRulesOf(function string, rules []ViewRule) []ViewRule {
	if !slices.ContainsFunc(rules, isPartialRule) {
		return rules
	}

	partial := strings.HasSuffix(strings.ToLower(function), "partial")

	return slices.DeleteFunc(slices.Clone(rules), func(rule ViewRule) bool { return isPartialRule(rule) != partial })
}

func isPartialRule(rule ViewRule) bool { return strings.Contains(rule.Path, "/_$") }

// namesView reports whether ref is given to a preset's function that shows a
// view.
func (r *Resolver) namesView(ref *Ref) bool {
	return r.Config.PerApplication && ref.Source == SourceFunctionArg && NamesView(ref.Name)
}

// ViewModule is the folders of the module a view is shown from,
// `view( view = "x", module = "shop" )`: none where it is not in the workspace
// or no literal.
func (r *Resolver) ViewModule(file string, ref *Ref) []string {
	if ref.Module == "" || ref.Module == ComputedModule || r.Lookups.ModuleDirs == nil {
		return nil
	}

	return r.Lookups.ModuleDirs(ref.Module, file)
}

// EntryPoint reads a link into a module by its URL, buildLink(
// "cbadmin.menus.edit" ), `cbadmin` being the module's entry point: the
// module's folders, and the event below it. Only a function that makes a URL
// is given one.
func (r *Resolver) EntryPoint(file string, ref *Ref) (dirs []string, event string) {
	if !r.Config.PerApplication || r.Lookups.EntryPoint == nil || ref.Source != SourceFunctionArg || !MakesURL(ref.Name) {
		return nil, ""
	}

	return r.Lookups.EntryPoint(Split(ref.Value), file)
}

// MakesURL reports whether a framework's function, by name in any case, turns
// its route into a URL, which the routes of a Router.cfc then read.
func MakesURL(function string) bool {
	switch strings.ToLower(function) {
	case "buildlink", "relocate", "setnextevent":
		return true
	default:
		return false
	}
}

// Module reads a route of a ColdBox module, `shop:api.Cart.save`: the folders
// of the modules of that name, the nearest to file first, and the event the
// module is given. Both are empty for any other route, one of a module that
// is not in the workspace included.
func (r *Resolver) Module(file, value string) (dirs []string, event string) {
	if !r.Config.PerApplication || r.Lookups.ModuleDirs == nil {
		return nil, ""
	}

	name, event, ok := strings.Cut(strings.TrimSpace(value), ":")
	if !ok || name == "" || !identifiers(Split(event)) {
		return nil, ""
	}

	if dirs = r.Lookups.ModuleDirs(name, file); len(dirs) == 0 {
		return nil, ""
	}

	return dirs, event
}

// Follows reports whether ref, written in file, is worth resolving: it is
// Plausible, or an event of a module in the workspace. One word is a route of
// a preset, relocate( "main" ) or setView( "home" ), only where it has a
// target: nothing about it says that it is one.
func (r *Resolver) Follows(file string, ref *Ref) bool {
	ref = r.Named(file, ref)

	if ref.NamedRoute {
		return len(r.byName(file, ref)) > 0
	}

	if ref.Unsure {
		return len(r.resolveNamed(file, ref)) > 0
	}

	if Plausible(ref.Value) {
		return true
	}

	if dirs, _ := r.Module(file, ref.Value); len(dirs) > 0 {
		return true
	}

	segs := Split(ref.Value)

	return r.Config.PerApplication && len(segs) == 1 && !strings.ContainsAny(ref.Value, "./") && identifiers(segs) &&
		len(r.resolveNamed(file, ref)) > 0
}

// inModule resolves event in the first of dirs, module folders, that has it.
func (r *Resolver) inModule(dirs []string, event string, ref *Ref) []Target {
	if ref.Source == SourceFunctionArg && NamesView(ref.Name) {
		return nil // a view is named with a module argument, not a prefix
	}

	return r.inDirs(dirs, event)
}

// inDirs resolves event in the first of dirs, each in a workspace root, that
// has it.
func (r *Resolver) inDirs(dirs []string, event string) []Target {
	for _, dir := range dirs {
		if root := r.rootOf(dir); root != "" {
			if ts := r.in(dir, root).Resolve(event); len(ts) > 0 {
				return ts
			}
		}
	}

	return nil
}

// rootOf is the innermost workspace root that holds path, or "".
func (r *Resolver) rootOf(path string) string {
	root := ""

	for _, candidate := range r.Roots {
		if len(candidate) > len(root) && under(path, candidate) {
			root = candidate
		}
	}

	return root
}

// NamesView reports whether a framework's function, by name in any case, is
// given a view template rather than an action.
func NamesView(function string) bool {
	switch strings.ToLower(function) {
	case "setview", "view", "renderview", "renderpartial", "includepartial":
		return true
	default:
		return false
	}
}

// Applications is each folder below the workspace root that file's application
// may be in, the nearest first: none for a project's own rules.
func (r *Resolver) Applications(file string) []string {
	dirs, _ := r.applications(file)

	return dirs
}

func (r *Resolver) applications(file string) (dirs []string, root string) {
	if !r.Config.PerApplication {
		return nil, ""
	}

	if root = r.rootOf(file); root == "" {
		return nil, ""
	}

	for dir := filepath.Dir(file); under(dir, root); dir = filepath.Dir(dir) {
		dirs = append(dirs, dir)
	}

	return dirs, root
}

// in is r with every lookup made from dir, a directory below root, and
// answering only with what is in it.
func (r *Resolver) in(dir, root string) *Resolver {
	rel, _ := filepath.Rel(root, dir)
	rel = filepath.ToSlash(rel) + "/"

	lookups := Lookups{HasMethod: r.Lookups.HasMethod}

	if r.Lookups.ComponentPath != nil {
		lookups.ComponentPath = func(component, _ string) string {
			file := r.Lookups.ComponentPath(component, dir)

			// A component is looked for above dir too: from controllers/,
			// controllers.main is found, but it is not in that folder's own
			// controllers folder.
			name, err := filepath.Rel(dir, strings.TrimSuffix(file, filepath.Ext(file)))
			if file == "" || err != nil || !strings.EqualFold(strings.ReplaceAll(filepath.ToSlash(name), "/", "."), component) {
				return ""
			}

			return file
		}
	}

	if r.Lookups.DirExists != nil {
		lookups.DirExists = func(name string) bool { return r.Lookups.DirExists(rel + name) }
	}

	if r.Lookups.FindFile != nil {
		lookups.FindFile = func(name string) string { return inside(r.Lookups.FindFile(rel+name), dir) }
	}

	return &Resolver{
		Config:  r.Config,
		prefix:  strings.ReplaceAll(rel, "/", "."),
		Lookups: lookups,
	}
}

func inside(file, dir string) string {
	if file == "" || !under(file, dir) {
		return ""
	}

	return file
}

func under(file, dir string) bool {
	rel, err := filepath.Rel(dir, file)

	return err == nil && filepath.IsLocal(rel) && rel != "."
}

// Resolve returns every target a route reaches, best first.
//
// More than one is a real answer, not a failure to decide: a view shared between
// products resolves into whichever product is serving the page, and which that is
// cannot be known statically. The caller decides whether to take the first, take
// them all, or mark the edge as a guess — on one workspace 497 of 523 resolvable
// routes were unambiguous and 26 genuinely reached several products.
//
// Controllers are tried before views because a route that names a real method is
// a call, and the view of the same name is usually the template that method
// renders — reporting the file and not the method would lose the edge that
// matters.
func (r *Resolver) Resolve(route string) []Target {
	segs := Split(route)
	if len(segs) == 0 {
		return nil
	}

	var (
		out  []Target
		seen = make(map[string]bool)
	)

	add := func(t Target) {
		key := string(t.Kind) + "\x00" + t.Component + "\x00" + strings.ToLower(t.Method) + "\x00" + t.Path
		if seen[key] {
			return
		}

		seen[key] = true

		out = append(out, t)
	}

	for _, exp := range r.Config.expansions(segs) {
		for i, rule := range r.Config.Controllers {
			if t, ok := r.controller(rule, exp.segs); ok {
				t.Rule = i
				t.Alias = exp.alias
				add(t)
			}
		}
	}

	for _, exp := range r.Config.expansions(segs) {
		for i, rule := range r.Config.Views {
			if t, ok := r.view(rule, exp.segs); ok {
				t.Rule = i
				t.Alias = exp.alias
				add(t)
			}
		}
	}

	return out
}

func (r *Resolver) controller(rule ControllerRule, segs []string) (Target, bool) {
	if r.Lookups.ComponentPath == nil || r.Lookups.HasMethod == nil {
		return Target{}, false
	}

	component, ok := expand(rule.Component, segs)
	if !ok || !r.Config.reads(segs, rule.Component, rule.Method) || component == "" {
		return Target{}, false
	}

	methods := expandAll(rule.Method, segs)
	if len(methods) == 0 {
		return Target{}, false
	}

	path := r.Lookups.ComponentPath(component, "")
	if path == "" {
		return Target{}, false
	}

	// The method check is not optional. A component template built from the first
	// segment or two matches far more routes than it should — every route starting
	// "acmeweb." resolves acmeweb.cfc — so without it a rule would claim routes it
	// has no method for and bury the rules below it that do. It is also what makes
	// :search safe: a start point that names nothing simply does not match.
	for _, method := range methods {
		if r.Lookups.HasMethod(path, method) {
			return Target{Kind: KindController, Component: r.prefix + component, Method: method, Path: path}, true
		}
	}

	return Target{}, false
}

func (r *Resolver) view(rule ViewRule, segs []string) (Target, bool) {
	exts := rule.Ext
	if len(exts) == 0 {
		exts = []string{".cfm"}
	}

	if rule.LongestDir {
		return r.longestDir(rule, segs, exts)
	}

	if rule.Path == "" {
		return Target{}, false
	}

	// The template controls its own separators: literal "/" between directories,
	// and whatever join the segment reference asks for inside a name. Rewriting
	// every dot to a slash here — which this did — made a dotted file name
	// impossible to express, and a dotted file name is exactly what a convention
	// like "webroot/${2}/${3+}" needs: webroot/assessment plus
	// dialog.objectivegroup.setup.cfm, not a directory called dialog.
	rel, ok := expand(rule.Path, segs)
	if !ok || !r.Config.reads(segs, rule.Path) || rel == "" {
		return Target{}, false
	}

	for _, ext := range exts {
		candidate := rel
		if !strings.HasSuffix(strings.ToLower(candidate), strings.ToLower(ext)) {
			candidate += ext
		}

		if p := r.findFile(rule.Root, candidate); p != "" {
			return Target{Kind: KindView, Path: p}, true
		}
	}

	return Target{}, false
}

// longestDir walks the split point between directory and file name from the right,
// taking the first one that names a directory that exists.
//
// From the right rather than the left: the file name carries dots of its own
// ("popup.lookup.filter.cfm"), so the leftmost directory that exists is almost
// never the one meant. "ui.web.general.popup.lookup.filter" has ui, ui/web and
// ui/web/general all real, and only the longest gives a file.
func (r *Resolver) longestDir(rule ViewRule, segs, exts []string) (Target, bool) {
	if r.Lookups.DirExists == nil || r.Lookups.FindFile == nil {
		return Target{}, false
	}

	for cut := len(segs) - 1; cut >= 1; cut-- {
		dir := strings.Join(segs[:cut], "/")
		if rule.Root != "" {
			dir = strings.TrimSuffix(rule.Root, "/") + "/" + dir
		}

		if !r.Lookups.DirExists(dir) {
			continue
		}

		name := strings.Join(segs[cut:], ".")
		for _, ext := range exts {
			if p := r.Lookups.FindFile(dir + "/" + name + ext); p != "" {
				return Target{Kind: KindView, Path: p}, true
			}
		}
	}

	return Target{}, false
}

func (r *Resolver) findFile(root, rel string) string {
	if r.Lookups.FindFile == nil {
		return ""
	}

	if root != "" {
		rel = strings.TrimSuffix(root, "/") + "/" + rel
	}

	return r.Lookups.FindFile(filepath.ToSlash(rel))
}

// Enabled reports whether the config does anything.
func (c *Config) Enabled() bool {
	hasSource := len(c.Attributes) > 0 || len(c.QueryParams) > 0 ||
		len(c.Properties) > 0 || len(c.Functions) > 0

	return hasSource && (len(c.Controllers) > 0 || len(c.Views) > 0)
}

func normalise(names []string) []string {
	out := make([]string, 0, len(names))

	for _, n := range names {
		if n = strings.ToLower(strings.TrimSpace(n)); n != "" {
			out = append(out, n)
		}
	}

	return out
}
