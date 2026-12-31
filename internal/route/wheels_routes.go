package route

import (
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

// wheelsScope is one block of a Wheels route file, `.scope( … )` to its
// `.end()`, with what it takes from the blocks around it.
type wheelsScope struct {
	call string // what opened it

	name, path, pkg, controller string

	// Of a resource, and what is inside one.
	member, collection                   string
	memberPath, collectionPath, nestPath string
	parentMember, parentNestPath         string
	actions                              []string

	shallow                 bool
	shallowName, shallowDir string

	// unknown is a block whose name or controller is no literal: what it
	// draws cannot be told.
	unknown bool

	opened int // where the call that opened it is
}

// isResource reports whether the scope was opened by resource() or resources().
func (s *wheelsScope) isResource() bool { return s.call == "resource" || s.call == "resources" }

// wheelsMapper reads a route file as Wheels' Mapper.cfc does: a chain of
// calls, each of which opens a block, closes one or draws a route.
type wheelsMapper struct {
	file   string
	vars   routerVars
	stack  []wheelsScope
	routes []DeclarativeRoute
	line   int // of the call being read
	args   []string
}

// restActions are the actions of resources(), in the order it draws them.
var restActions = []string{"index", "create", "new", "edit", "show", "update", "delete"}

// ScanWheelsRoutes reads the routes a Wheels config/routes.cfm draws, those of
// resources() included, each with the name linkTo( route = "…" ) gives. A
// route whose name, controller or action is no literal is left out.
func ScanWheelsRoutes(file, content string) []DeclarativeRoute {
	m := &wheelsMapper{file: file, vars: routerVars{content: content}, stack: make([]wheelsScope, 1, 8)}
	m.scan(content, 0, len(content), 0)

	return m.routes
}

// scan reads the calls in content[from:to], whose first line is line.
func (m *wheelsMapper) scan(content string, from, to, line int) {
	for i := from; i < to; {
		if next := parser.SkipOpaque(content, i); next > i {
			line += strings.Count(content[i:min(next, to)], "\n")
			i = next

			continue
		}

		if content[i] != '.' {
			if content[i] == '\n' {
				line++
			}

			i++

			continue
		}

		start := lex.SkipSpace(content, i+1)

		end := start
		for end < to && lex.IsWord(content[end]) {
			end++
		}

		open := lex.SkipSpace(content, end)
		if start == end || open >= to || content[open] != '(' {
			i++

			continue
		}

		line += strings.Count(content[i:open], "\n")

		args, closeAt, endLine := readCallArgs(content, open, line)
		if closeAt < 0 || closeAt >= to {
			return // a call still being written
		}

		m.args, m.line = args, line
		depth, drawn, name := len(m.stack), len(m.routes), strings.ToLower(content[start:end])
		around := *m.top()
		m.call(name)

		if name == "end" {
			m.closed(around.opened, closeAt+1)
		}

		opened := len(m.stack) > depth
		if opened {
			m.top().opened = i
		}

		for k := range m.routes[drawn:] {
			r := &m.routes[drawn+k]
			r.Start, r.End = i, closeAt+1
			r.scopeName, r.scopePath, r.scopePkg = around.name, around.path, around.pkg

			if name == "resource" || name == "resources" {
				r.resources = name

				if !opened || m.arg("callback", -1) != "" {
					r.blockEnd = closeAt + 1
				}
			} else {
				r.ActionAt = actionAt(content, open, r.Action)
			}
		}

		// The blocks a callback draws in are closed for it.
		if m.arg("callback", -1) != "" {
			m.scan(content, open+1, closeAt, line)

			if opened && len(m.stack) > depth {
				m.end()
			}
		}

		i, line = closeAt+1, endLine
	}
}

// closed notes that the block opened at start ends at end.
func (m *wheelsMapper) closed(start, end int) {
	for i := range m.routes {
		if r := &m.routes[i]; r.Start == start && r.blockEnd == 0 {
			r.blockEnd = end
		}
	}
}

// actionAt is where the call whose arguments open at open names action,
// `to = "users##show"` or `action = "show"`, or 0.
func actionAt(content string, open int, action string) int {
	spans, _, _ := stringsInCall(content, open)
	for i := range spans {
		span := &spans[i]
		if span.start == span.end || span.nested {
			continue
		}

		at := span.end - len(action)
		if at < span.start || !strings.EqualFold(content[at:span.end], action) {
			continue
		}

		if at > span.start && content[at-1] == '#' && (span.arg == "to" || span.arg == "") || at == span.start && span.arg == "action" {
			return at
		}
	}

	return 0
}

// top is the innermost block.
func (m *wheelsMapper) top() *wheelsScope { return &m.stack[len(m.stack)-1] }

// arg is the source of the call's argument name, at position pos if it is not
// named.
func (m *wheelsMapper) arg(name string, pos int) string {
	if pos < 0 {
		pos = len(m.args)
	}

	return callArg(m.args, name, pos)
}

// text is the literal value of an argument, and whether it is given. known is
// false where it is given and is no literal.
func (m *wheelsMapper) text(name string, pos int) (value string, given, known bool) {
	expr := m.arg(name, pos)
	if expr == "" {
		return "", false, true
	}

	value, known = m.vars.value(expr)
	value = strings.ReplaceAll(value, "##", "\x00")

	if strings.Contains(value, "#") {
		known = false
	}

	return strings.ReplaceAll(value, "\x00", "#"), true, known
}

// flag reports whether an argument is given as true.
func (m *wheelsMapper) flag(name string, pos int) bool {
	switch strings.ToLower(strings.Trim(m.arg(name, pos), `"'`)) {
	case "true", "yes", "1":
		return true
	default:
		return false
	}
}

// call reads one call of the chain, by its name in lower case.
func (m *wheelsMapper) call(name string) {
	switch name {
	case "get", "post", "put", "patch", "delete":
		m.match(strings.ToUpper(name))
	case "root":
		m.root()
	case "resource", "resources":
		m.resource(name)
	case "member", "collection":
		m.push(name, m.pathOf(name))
	case "scope":
		m.scope(name, 0, 1, 2, 3)
	case "group":
		m.scope(name, 0, 1, -1, -1)
	case "namespace":
		m.scope(name, 0, 2, 1, -1)
	case "package":
		m.scope(name, 0, -1, 1, -1)
	case "controller":
		m.scope(name, 1, 2, -1, 0)
	case "api":
		m.scope(name, 1, 0, -1, -1)
	case "version":
		m.scope(name, 2, 1, -1, -1)
	case "constraints":
		m.push(name, "")
	case "end":
		m.end()
	}
}

func (m *wheelsMapper) pathOf(call string) string {
	if call == "member" {
		return m.top().memberPath
	}

	return m.top().collectionPath
}

// push opens a block below path, taking everything else from the one it is in.
func (m *wheelsMapper) push(call, path string) *wheelsScope {
	scope := *m.top()
	scope.call = call

	if path != "" {
		scope.path = strings.Trim(scope.path+"/"+strings.Trim(path, "/"), "/")

		if !m.top().isResource() {
			scope.shallowDir = strings.Trim(scope.shallowDir+"/"+strings.Trim(path, "/"), "/")
		}
	}

	m.stack = append(m.stack, scope)

	return m.top()
}

// named adds name to the names of a block's routes.
func (s *wheelsScope) named(name string, inResource bool) {
	if name == "" {
		return
	}

	if !inResource {
		s.shallowName = name
	}

	s.name = joinName(s.name, name)
}

// scope opens a block that is no resource's: the arguments are the positions
// of its name, path, package and controller.
func (m *wheelsMapper) scope(call string, namePos, pathPos, pkgPos, controllerPos int) {
	inResource := m.top().isResource()

	name, hasName, ok1 := m.text("name", namePos)
	path, hasPath, _ := m.text("path", pathPos)
	pkg, hasPkg, ok2 := m.text("package", pkgPos)
	controller, _, ok3 := m.text("controller", controllerPos)

	switch call {
	case "namespace", "package":
		if !hasPkg {
			pkg = name
		}

		if !hasPath && call == "namespace" {
			path = hyphenize(name)
		}
	case "controller":
		if !hasName {
			name = controller
		}

		if !hasPath {
			path = hyphenize(controller)
		}
	case "api":
		if !hasName {
			name = "api"
		}

		if !hasPath {
			path = "api"
		}
	case "version":
		number := strings.Trim(m.arg("number", 0), `"'`)
		if !hasName {
			name = "v" + number
		}

		if !hasPath {
			path = "v" + number
		}
	}

	scope := m.push(call, path)
	scope.named(name, inResource)
	scope.unknown = scope.unknown || !ok1 || !ok2 || !ok3

	if pkg != "" {
		scope.pkg = strings.Trim(scope.pkg+"."+pkg, ".")
	}

	if controller != "" {
		scope.controller = controller
	}

	if m.arg("shallow", -1) != "" {
		scope.shallow = m.flag("shallow", -1)
	}
}

// resource draws the routes of resource() or resources(), and leaves its block
// open where it is nested.
func (m *wheelsMapper) resource(call string) {
	names, _, ok := m.text("name", 0)
	nested := m.flag("nested", 1) || m.arg("callback", -1) != ""
	list := strings.Split(names, ",")

	for _, name := range list {
		m.oneResource(call, strings.TrimSpace(name), ok && name != "", len(list) == 1)

		if !nested {
			m.end()
		}
	}
}

func (m *wheelsMapper) oneResource(call, name string, known, ownPath bool) {
	path, hasPath, _ := m.text("path", 2)
	if !hasPath || !ownPath {
		path = hyphenize(name)
	}

	path = strings.Trim(path, "/")

	controller, hasController, ok1 := m.text("controller", 3)
	singular, hasSingular, ok2 := m.text("singular", 4)
	plural, hasPlural, _ := m.text("plural", 5)

	parent := *m.top()
	if parent.member != "" {
		m.push(call, parent.nestPath)
		m.top().named(parent.member, parent.isResource())
		m.top().parentMember, m.top().parentNestPath = parent.member, parent.nestPath
	} else {
		m.push(call, "")
	}

	scope := m.top()
	scope.collectionPath, scope.memberPath, scope.nestPath = path, path, path
	scope.actions = restActions[1:]

	if call == "resources" {
		if !hasSingular {
			singular = Singularize(name)
		}

		plural = name
		scope.collection = name

		if strings.EqualFold(singular, plural) {
			scope.collection += "Index"
		}

		scope.nestPath += "/[" + singular + "Key]"
		scope.memberPath += "/[key]"
		scope.actions = restActions
	} else {
		if !hasPlural {
			plural = Pluralize(name)
		}

		singular = name
		scope.collection = name
	}

	if !hasController {
		controller = plural
	}

	scope.member, scope.controller = singular, controller
	scope.unknown = scope.unknown || !known || !ok1 || !ok2

	if only := m.arg("only", 6); only != "" {
		scope.actions = m.vars.actionList(only)
	}

	if except := m.vars.actionList(m.arg("except", 7)); len(except) > 0 {
		scope.actions = slices.DeleteFunc(slices.Clone(scope.actions), func(a string) bool { return slices.Contains(except, a) })
	}

	if m.arg("shallow", 8) != "" {
		scope.shallow = m.flag("shallow", 8)
	}

	m.restRoutes()
}

// restRoutes draws the routes of the resource just opened. Wheels does when
// the block ends, which changes neither their names nor where they lead.
func (m *wheelsMapper) restRoutes() {
	for _, r := range [...]struct{ block, verb, name, action string }{
		{"collection", "GET", "", "index"},
		{"collection", "POST", "", "create"},
		{"new", "GET", "new", "new"},
		{"member", "GET", "edit", "edit"},
		{"member", "GET", "", "show"},
		{"member", "PATCH", "", "update"},
		{"member", "PUT", "", "update"},
		{"member", "DELETE", "", "delete"},
	} {
		if !slices.Contains(m.top().actions, r.action) {
			continue
		}

		m.push(r.block, m.pathOf(r.block))
		m.draw(r.verb, r.name, r.name, m.top().controller, r.action, "")
		m.end()
	}
}

// end closes the innermost block, but not the file.
func (m *wheelsMapper) end() {
	if len(m.stack) > 1 {
		m.stack = m.stack[:len(m.stack)-1]
	}
}

// match reads get( … ) and its like.
func (m *wheelsMapper) match(verb string) {
	if m.arg("redirect", 7) != "" {
		return // it leads to a URL
	}

	name, _, ok1 := m.text("name", 0)
	pattern, hasPattern, _ := m.text("pattern", 1)
	to, hasTo, ok2 := m.text("to", 2)
	controller, hasController, ok3 := m.text("controller", 3)
	action, hasAction, ok4 := m.text("action", 4)
	pkg, _, ok5 := m.text("package", 5)

	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 {
		return
	}

	if hasTo {
		controller, action = splitTo(to)
	} else {
		if !hasController {
			controller = m.top().controller
		}

		if !hasAction && !strings.Contains(pattern, "[action]") {
			action = name
		}
	}

	if !hasPattern {
		pattern = hyphenize(name)
	}

	on, _, _ := m.text("on", 6)
	if on = strings.ToLower(on); on == "member" || on == "collection" {
		m.push(on, m.pathOf(on))
		defer m.end()
	}

	m.draw(verb, name, pattern, controller, action, pkg)
}

// splitTo reads `controller##action`, which is `controller#action` once
// unescaped.
func splitTo(to string) (controller, action string) {
	controller, action, ok := strings.Cut(to, "#")
	if !ok {
		return to, to
	}

	return controller, action[strings.LastIndexByte(action, '#')+1:]
}

// root draws the home page's route, which goes to home.index where the
// application says nothing else.
func (m *wheelsMapper) root() {
	to, given, known := m.text("to", 0)
	if !known {
		return
	}

	verb, hasVerb, _ := m.text("method", 2)
	if !hasVerb {
		verb = "GET"
	}

	controller, action := "home", "index"
	if given {
		controller, action = splitTo(to)
	}

	m.draw(strings.ToUpper(verb), "root", "", controller, action, "")
}

// draw adds a route to the block it is in, as Mapper.cfc's $match names it.
func (m *wheelsMapper) draw(verb, name, pattern, controller, action, pkg string) {
	scope := m.top()

	// A controller or an action the URL gives has nowhere to lead yet.
	if scope.unknown || controller == "" || action == "" || strings.ContainsAny(controller+action, "[#") {
		return
	}

	handler := strings.Trim(scope.pkg+"."+pkg, ".") + "." + controller
	outer, path := scope.name, scope.path

	if scope.shallow {
		outer, path = scope.shallowName, scope.shallowPath()

		if (scope.call == "collection" || scope.call == "new") && scope.parentMember != "" {
			outer = joinName(outer, scope.parentMember)
		}
	}

	switch scope.call {
	case "resource", "resources", "collection":
		name = joinName(name, outer, scope.collection)
	case "member", "new":
		name = joinName(name, outer, scope.member)
	default:
		name = joinName(outer, scope.collection, name)
	}

	m.routes = append(m.routes, DeclarativeRoute{
		Framework: "wheels", Method: verb, Pattern: joinURLPattern(path, strings.ReplaceAll(pattern, "(.[format])", "")), Name: name,
		Handler: strings.Trim(strings.ReplaceAll(handler, "/", "."), "."), Action: action, File: m.file, Line: m.line,
	})
}

// shallowPath is the path of a route in a shallow resource, which leaves the
// resources around it out where the route has a key of its own.
func (s *wheelsScope) shallowPath() string {
	path := ""

	switch s.call {
	case "member":
		path = s.memberPath
	case "collection", "new":
		path = s.collectionPath
		if s.parentMember != "" {
			path = s.parentNestPath + "/" + path
		}
	}

	return s.shallowDir + "/" + path
}

// joinName is the parts of a route's name as one camelCase word.
func joinName(parts ...string) string {
	var b strings.Builder

	for _, part := range parts {
		if b.Len() > 0 && part != "" {
			part = strings.ToUpper(part[:1]) + part[1:]
		}

		b.WriteString(part)
	}

	return b.String()
}

// NamedRoutesReader is a Lookups.NamedRoutes that reads the route files with
// read, each parsed again only once its text has changed.
func NamedRoutesReader(read func(path string) (string, bool)) func(path string) []DeclarativeRoute {
	type parsed struct {
		content string
		routes  []DeclarativeRoute
	}

	var cache sync.Map // of parsed, by path

	return func(path string) []DeclarativeRoute {
		content, ok := read(path)
		if !ok {
			return nil
		}

		if had, ok := cache.Load(path); ok {
			if had, _ := had.(parsed); had.content == content {
				return had.routes
			}
		}

		routes := ScanWheelsRoutes(filepath.Clean(path), content)
		cache.Store(path, parsed{content, routes})

		return routes
	}
}
