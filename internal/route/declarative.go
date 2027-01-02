package route

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

// DeclarativeRoute represents an HTTP route declared in source code rather than
// inferred purely from a dotted convention string:
//   - ColdBox Router.cfc: route("/api/users/:id").to("users.show"), get("/posts", "posts.index"), resources("photos")
//   - Taffy: @taffy_uri /users/{id} or taffy_uri="/users/{id}" on a component with get/post/put/patch/delete methods
//   - Native CFML REST: component rest="true" restpath="/orders" with httpmethod="..." / restpath="..." functions
type DeclarativeRoute struct {
	Framework string // "coldbox", "taffy", "rest"
	Method    string // HTTP method ("GET", "POST", "PUT", "PATCH", "DELETE", "ANY")
	Pattern   string // Normalized URL pattern starting with "/"
	Name      string // Optional named route (e.g. ColdBox .as("users.show") / as="users.show")
	Handler   string // ColdBox handler.action (or handler name) when declared in Router.cfc
	Action    string // Target method name when known
	File      string // Source file declaring the route
	Line      int    // 0-based line number of the declaration

	// Of a Wheels or a ColdBox route, Start and End are the byte offsets of the
	// call that draws it, and ActionAt that of its action's name there, or 0
	// where the call does not write it: resources( "users" ) names no action.
	Start, End, ActionAt int

	// resources is the call that draws all of a resource's routes, or "", and
	// blockEnd where the block it opens ends. Of a Wheels route, scope… is what
	// the blocks around the call give it.
	resources                      string
	blockEnd                       int
	scopeName, scopePath, scopePkg string
}

// IsHTTPPathQuery reports whether q looks like an HTTP route query (e.g.
// "/api/users/42" or "GET /api/users/42") rather than a dotted convention route.
func IsHTTPPathQuery(q string) bool {
	_, path := splitMethodAndPath(q)

	return strings.HasPrefix(path, "/")
}

// ScanDeclarativeRoutes extracts ColdBox Router.cfc, Taffy, and native CFML REST
// route declarations from a single CFML source file.
func ScanDeclarativeRoutes(filePath, content string) []DeclarativeRoute {
	var out []DeclarativeRoute

	base := strings.ToLower(filepath.Base(filePath))
	if base == "router.cfc" || parser.IndexFold(content, ".to(") >= 0 || parser.IndexFold(content, ".toHandler(") >= 0 {
		out = append(out, scanColdBoxRouter(filePath, content)...)
	}

	if hasTaffyURI(content) {
		out = append(out, scanTaffyComponent(filePath, content)...)
	}

	if hasNativeREST(content) {
		out = append(out, scanNativeRESTComponent(filePath, content)...)
	}

	return out
}

// MatchDeclarativeRoute returns all routes in list that match query.
// query may be "/api/users/42" or "GET /api/users/42".
func MatchDeclarativeRoute(routes []DeclarativeRoute, query string) []DeclarativeRoute {
	wantMethod, wantPath := splitMethodAndPath(query)
	if wantPath == "" {
		return nil
	}

	wantSegs := splitURLSegments(wantPath)

	var matches []DeclarativeRoute

	for i := range routes {
		r := &routes[i]
		if wantMethod != "" && r.Method != "" && r.Method != "ANY" && !strings.EqualFold(r.Method, wantMethod) {
			continue
		}

		if matchURLSegments(splitURLSegments(r.Pattern), wantSegs) {
			matches = append(matches, *r)
		}
	}

	return matches
}

func splitMethodAndPath(q string) (method, path string) {
	q = strings.TrimSpace(q)
	if q == "" {
		return "", ""
	}

	if sp := strings.IndexByte(q, ' '); sp > 0 {
		m := strings.ToUpper(strings.TrimSpace(q[:sp]))
		switch m {
		case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS":
			rest := strings.TrimSpace(q[sp+1:])

			return m, stripQueryAndFragment(rest)
		}
	}

	return "", stripQueryAndFragment(q)
}

func stripQueryAndFragment(p string) string {
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}

	return p
}

func normalizeURLPattern(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return "/"
	}

	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}

	for len(p) > 1 && strings.HasSuffix(p, "/") {
		p = p[:len(p)-1]
	}

	return p
}

func joinURLPattern(base, sub string) string {
	b := strings.Trim(strings.TrimSpace(base), "/")

	s := strings.Trim(strings.TrimSpace(sub), "/")
	switch {
	case b == "" && s == "":
		return "/"
	case b == "":
		return "/" + s
	case s == "":
		return "/" + b
	default:
		return "/" + b + "/" + s
	}
}

func splitURLSegments(p string) []string {
	p = strings.Trim(p, "/")
	if p == "" {
		return nil
	}

	return strings.Split(p, "/")
}

func matchURLSegments(pattern, actual []string) bool {
	if len(pattern) != len(actual) {
		return false
	}

	for i := range pattern {
		seg := pattern[i]
		if seg == "*" {
			continue
		}

		if strings.HasPrefix(seg, ":") && len(seg) > 1 {
			continue
		}

		if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") && len(seg) > 2 {
			continue
		}

		if !strings.EqualFold(seg, actual[i]) {
			return false
		}
	}

	return true
}

// ---------------------------------------------------------------------------
// ColdBox Router.cfc scanner
// ---------------------------------------------------------------------------

func scanColdBoxRouter(filePath, content string) []DeclarativeRoute {
	var out []DeclarativeRoute

	vars := &routerVars{content: content}
	n := len(content)
	line := 0
	inBlockComment := false

	for i := 0; i < n; {
		c := content[i]
		if c == '\n' {
			line++
			i++

			continue
		}

		if inBlockComment {
			if c == '*' && i+1 < n && content[i+1] == '/' {
				inBlockComment = false
				i += 2

				continue
			}

			i++

			continue
		}

		if c == '/' && i+1 < n && content[i+1] == '/' {
			for i < n && content[i] != '\n' {
				i++
			}

			continue
		}

		if c == '/' && i+1 < n && content[i+1] == '*' {
			inBlockComment = true
			i += 2

			continue
		}

		if c == '"' || c == '\'' {
			i, line = skipQuotedLiteral(content, i, line)

			continue
		}

		if lex.IsWordStart(c) {
			var found []DeclarativeRoute

			found, i, line = scanColdBoxCallAt(filePath, vars, i, line)
			out = append(out, found...)

			continue
		}

		i++
	}

	return out
}

func scanColdBoxCallAt(filePath string, vars *routerVars, i, line int) (found []DeclarativeRoute, nextIdx, nextLine int) {
	content := vars.content

	n := len(content)
	if i > 0 && content[i-1] == '.' && !chainsRoute(content, i) {
		for i < n && lex.IsIdent(content[i]) {
			i++
		}

		return nil, i, line
	}

	tokStart := i
	for i < n && lex.IsIdent(content[i]) {
		i++
	}

	name := strings.ToLower(content[tokStart:i])
	callLine := line

	j := lex.SkipSpace(content, i)
	if j >= n || content[j] != '(' {
		return nil, i, line
	}

	// Only a route call's arguments are read: reading every call's, to throw
	// them away, cost the square of the depth where calls nest.
	switch name {
	case "route", "get", "post", "put", "patch", "delete", "options", "head", "resources", "apiresources":
	default:
		return nil, i, line
	}

	args, closeIdx, newLine := readCallArgs(content, j, line)
	if closeIdx < 0 {
		return nil, i, line
	}

	switch name {
	case "route":
		pattern := firstStringArg(args, "pattern")
		if pattern == "" {
			return nil, closeIdx + 1, newLine
		}

		chain, endIdx, endLine := readColdBoxChain(content, closeIdx+1, newLine)
		if chain.routeName == "" {
			chain.routeName = namedStringArg(args, "as")
		}

		// route( "/home", "main.index" ) names its handler itself.
		if target := extractLeadingQuoted(callArg(args, "target", 1)); target != "" {
			chain.handler = target
		}

		if chain.handler != "" || chain.action != "" || chain.routeName != "" {
			if chain.method == "" {
				chain.method = "ANY"
			}

			found = append(found, chain.routes(&DeclarativeRoute{
				Framework: "coldbox",
				Method:    chain.method,
				Pattern:   vars.pattern(pattern),
				Name:      chain.routeName,
				File:      filePath,
				Line:      callLine,
				Start:     tokStart,
				End:       endIdx,
			})...)
		}

		return found, endIdx, endLine

	case "get", "post", "put", "patch", "delete", "options", "head":
		return scanColdBoxVerbCall(filePath, vars, name, args, tokStart, j, callLine, closeIdx, newLine)

	case "resources", "apiresources":
		found = scanColdBoxResourcesCall(filePath, vars, args, callLine, name == "apiresources")
		for k := range found {
			found[k].Start, found[k].End, found[k].resources = tokStart, closeIdx+1, name
		}

		return found, closeIdx + 1, newLine
	}

	return nil, i, line
}

func scanColdBoxVerbCall(filePath string, vars *routerVars, name string, args []string, tokStart, openIdx, callLine, closeIdx, newLine int) (found []DeclarativeRoute, nextIdx, nextLine int) {
	if len(args) >= 2 {
		pattern := firstStringArg(args[:1], "pattern")

		target := firstStringArg(args[1:], "target")
		if pattern != "" && target != "" {
			chain, endIdx, endLine := readColdBoxChain(vars.content, closeIdx+1, newLine)
			if chain.routeName == "" {
				chain.routeName = namedStringArg(args, "as")
			}

			h, a := splitHandlerAction(target, "")
			actAt := 0

			if a != "" {
				actAt = coldBoxTargetActionAt(vars.content, openIdx, target, a)
			}

			found = append(found, DeclarativeRoute{
				Framework: "coldbox",
				Method:    strings.ToUpper(name),
				Pattern:   vars.pattern(pattern),
				Name:      chain.routeName,
				Handler:   h,
				Action:    a,
				ActionAt:  actAt,
				File:      filePath,
				Line:      callLine,
				Start:     tokStart,
				End:       endIdx,
			})

			return found, endIdx, endLine
		}

		return found, closeIdx + 1, newLine
	}

	if len(args) == 1 {
		pattern := firstStringArg(args, "pattern")
		if pattern != "" {
			chain, endIdx, endLine := readColdBoxChain(vars.content, closeIdx+1, newLine)
			if chain.handler != "" || chain.action != "" || chain.routeName != "" {
				chain.actions = nil
				found = append(found, chain.routes(&DeclarativeRoute{
					Framework: "coldbox",
					Method:    strings.ToUpper(name),
					Pattern:   vars.pattern(pattern),
					Name:      chain.routeName,
					File:      filePath,
					Line:      callLine,
					Start:     tokStart,
					End:       endIdx,
				})...)
			}

			return found, endIdx, endLine
		}
	}

	return nil, closeIdx + 1, newLine
}

// coldBoxTargetActionAt locates the action suffix inside a 2-arg ColdBox verb
// call target string literal (e.g. get("/posts", "posts.index")).
func coldBoxTargetActionAt(content string, openIdx int, target, action string) int {
	spans, _, _ := stringsInCall(content, openIdx)
	for i := range spans {
		span := &spans[i]
		if span.nested || span.end-span.start != len(target) {
			continue
		}

		if (span.arg == "" && i >= 1 || span.arg == "target") && strings.EqualFold(content[span.start:span.end], target) {
			at := span.end - len(action)
			if at > span.start && content[at-1] == '.' && strings.EqualFold(content[at:span.end], action) {
				return at
			}
		}
	}

	return 0
}

// coldBoxActionArgAt locates the quoted action literal inside toAction(...) or
// withAction(...), skipping parameter names and comments.
func coldBoxActionArgAt(content string, openIdx int, action string) int {
	spans, _, _ := stringsInCall(content, openIdx)
	for i := range spans {
		span := &spans[i]
		if span.nested || span.end-span.start != len(action) {
			continue
		}

		if (span.arg == "" || span.arg == "action") && strings.EqualFold(content[span.start:span.end], action) {
			return span.start
		}
	}

	return 0
}

// chainsRoute reports whether the call at i, after a dot, draws a route on the
// chain of the one before it: route( … ).to( … ).route( … ).
func chainsRoute(content string, i int) bool {
	before := strings.TrimRight(content[:i-1], " \t\r\n")
	if !strings.HasSuffix(before, ")") {
		return false
	}

	end := i
	for end < len(content) && lex.IsIdent(content[end]) {
		end++
	}

	switch strings.ToLower(content[i:end]) {
	case "route", "resources", "apiresources":
		return true
	default:
		return false
	}
}

type coldBoxChain struct {
	handler   string
	action    string
	method    string
	routeName string

	actionAt int
	actions  []verbAction
}

// verbAction is one entry of toAction( { GET : "index", POST : "save" } ).
type verbAction struct {
	verb, action string
	at           int
}

// routes are the routes a chain draws, one for each verb its action names.
func (c *coldBoxChain) routes(r *DeclarativeRoute) []DeclarativeRoute {
	if len(c.actions) == 0 {
		r.Handler, r.Action = splitHandlerAction(c.handler, c.action)
		r.ActionAt = c.actionAt

		return []DeclarativeRoute{*r}
	}

	out := make([]DeclarativeRoute, 0, len(c.actions))

	for _, a := range c.actions {
		r.Handler, r.Method, r.Action, r.ActionAt = c.handler, a.verb, a.action, a.at
		out = append(out, *r)
	}

	return out
}

// verbActions reads the struct of actions by verb in the one argument of the
// call whose parenthesis is at open.
func verbActions(content string, open, closeAt int) []verbAction {
	var out []verbAction

	i := lex.SkipSpace(content, open+1)
	if i >= closeAt || content[i] != '{' {
		return nil
	}

	for i++; i < closeAt; {
		i = lex.SkipSpace(content, i)

		start := i
		if start < closeAt && (content[start] == '"' || content[start] == '\'') {
			start++
		}

		end := start
		for end < closeAt && lex.IsWord(content[end]) {
			end++
		}

		next := end
		if start > i {
			next++
		}

		next = lex.SkipSpace(content, min(next, closeAt))
		if end == start || next >= closeAt || content[next] != ':' && content[next] != '=' {
			return out
		}

		at := lex.SkipSpace(content, next+1)
		if at >= closeAt || content[at] != '"' && content[at] != '\'' {
			return out
		}

		stop := parser.SkipOpaque(content, at)
		if stop <= at+1 || stop > closeAt {
			return out
		}

		out = append(out, verbAction{verb: strings.ToUpper(content[start:end]), action: content[at+1 : stop-1], at: at + 1})

		if i = lex.SkipSpace(content, stop); i >= closeAt || content[i] != ',' {
			return out
		}

		i++
	}

	return out
}

func readColdBoxChain(content string, start, startLine int) (chain coldBoxChain, endIdx, endLine int) {
	i := start
	line := startLine
	n := len(content)

	for {
		j, l := skipSpaceAndComments(content, i, line)
		if j >= n || content[j] != '.' {
			return chain, i, line
		}

		j++

		k := j
		for k < n && lex.IsIdent(content[k]) {
			k++
		}

		chainName := strings.ToLower(content[j:k])

		k = lex.SkipSpace(content, k)
		if k >= n || content[k] != '(' {
			return chain, i, line
		}

		args, closeIdx, nl := readCallArgs(content, k, l)
		if closeIdx < 0 {
			return chain, i, line
		}

		switch chainName {
		case "route", "resources", "apiresources":
			return chain, i, line // the next route of the chain
		case "to":
			if v := firstStringArg(args, "event"); v != "" {
				chain.handler = v
			}
		case "tohandler":
			if v := firstStringArg(args, "handler"); v != "" {
				chain.handler = v
			}
		case "toaction", "withaction":
			chain.actions = verbActions(content, k, closeIdx)

			if v := firstStringArg(args, "action"); v != "" {
				chain.action = v
				chain.actionAt = coldBoxActionArgAt(content, k, v)
			}
		case "withhandler":
			if v := firstStringArg(args, "handler"); v != "" {
				chain.handler = v
			}
		case "as":
			if v := firstStringArg(args, "name"); v != "" {
				chain.routeName = v
			}
		case "withverbs":
			if v := firstStringArg(args, "verbs"); v != "" && !strings.Contains(v, ",") {
				chain.method = strings.ToUpper(v)
			}
		case "get", "post", "put", "patch", "delete":
			chain.method = strings.ToUpper(chainName)
		}

		i = closeIdx + 1
		line = nl
	}
}

func splitHandlerAction(handler, action string) (outHandler, outAction string) {
	if action != "" {
		return handler, action
	}

	if dot := strings.LastIndexByte(handler, '.'); dot > 0 && dot+1 < len(handler) {
		return handler[:dot], handler[dot+1:]
	}

	return handler, "index"
}

// ---------------------------------------------------------------------------
// Taffy (@taffy_uri / taffy_uri="...") scanner
// ---------------------------------------------------------------------------

func hasTaffyURI(content string) bool {
	return parser.IndexFold(content, "taffy_uri") >= 0 || parser.IndexFold(content, "taffy:uri") >= 0
}

func scanTaffyComponent(filePath, content string) []DeclarativeRoute {
	pattern, declLine := extractTaffyURI(content)
	if pattern == "" {
		return nil
	}

	pattern = normalizeURLPattern(pattern)

	funcs := parser.ParseFunctionDefs("", content)

	var out []DeclarativeRoute

	for i := range funcs {
		fn := &funcs[i]
		// A property's generated accessor is no endpoint.
		if fn.Generated {
			continue
		}

		m := strings.ToUpper(fn.Name)
		switch m {
		case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS":
			out = append(out, DeclarativeRoute{
				Framework: "taffy",
				Method:    m,
				Pattern:   pattern,
				Action:    fn.Name,
				File:      filePath,
				Line:      int(fn.Line),
			})
		}
	}

	if len(out) == 0 {
		out = append(out, DeclarativeRoute{
			Framework: "taffy",
			Method:    "ANY",
			Pattern:   pattern,
			File:      filePath,
			Line:      declLine,
		})
	}

	return out
}

func extractTaffyURI(content string) (string, int) {
	idx := -1
	for l := range strings.SplitSeq(content, "\n") {
		idx++

		pos := parser.IndexFold(l, "taffy_uri")
		if pos < 0 {
			pos = parser.IndexFold(l, "taffy:uri")
		}

		if pos < 0 {
			continue
		}

		rest := strings.TrimSpace(l[pos+len("taffy_uri"):])
		// Attribute form: taffy_uri="/users/{id}" or taffy:uri="/users/{id}"
		if strings.HasPrefix(rest, "=") {
			val := extractLeadingQuoted(strings.TrimSpace(rest[1:]))
			if val != "" {
				return val, idx
			}

			continue
		}
		// Docblock form: * @taffy_uri /users/{id}
		if pos > 0 && l[pos-1] == '@' {
			// Take up to whitespace or comment end "*/"
			if closeComment := strings.Index(rest, "*/"); closeComment >= 0 {
				rest = rest[:closeComment]
			}

			end := strings.IndexAny(rest, " \t\r")
			if end < 0 {
				end = len(rest)
			}

			val := strings.TrimSpace(rest[:end])
			if val != "" {
				return val, idx
			}
		}
	}

	return "", 0
}

// ---------------------------------------------------------------------------
// Native CFML REST (rest="true" restpath="...") scanner
// ---------------------------------------------------------------------------

func hasNativeREST(content string) bool {
	return parser.IndexFold(content, "restpath") >= 0 || parser.IndexFold(content, "httpmethod") >= 0
}

func scanNativeRESTComponent(filePath, content string) []DeclarativeRoute {
	start, open, ok := parser.ComponentDeclarationSpan(content)
	if !ok || start < 0 || open <= start || open > len(content) {
		return nil
	}

	header := content[start:open]
	restAttr := extractAttrValue(header, "rest")

	basePath := extractAttrValue(header, "restpath")
	if !strings.EqualFold(restAttr, "true") && !strings.EqualFold(restAttr, "yes") && basePath == "" {
		return nil
	}

	funcs := parser.ParseFunctionDefs("", content)
	lineTab := parser.NewLineTable(content)

	var out []DeclarativeRoute

	for i := range funcs {
		fn := &funcs[i]
		if fn.Generated {
			continue
		}

		// Inspect the function's declaration header (from fn.Line through the
		// opening '{' or '>' of the function tag/signature, bounded to 8 lines).
		fnLine := int(fn.Line)
		if fnLine < 0 || fnLine >= lineTab.Lines() {
			continue
		}

		sigStart, sigEnd := lineTab.Span(fnLine, fnLine+7, len(content))

		sig := content[sigStart:sigEnd]
		if end := findUnquotedHeaderEnd(sig); end >= 0 {
			sig = sig[:end]
		}

		httpMethod := strings.ToUpper(extractAttrValue(sig, "httpmethod"))

		subPath := extractAttrValue(sig, "restpath")
		if httpMethod == "" && subPath == "" {
			continue
		}

		if httpMethod == "" {
			httpMethod = "ANY"
		}

		out = append(out, DeclarativeRoute{
			Framework: "rest",
			Method:    httpMethod,
			Pattern:   joinURLPattern(basePath, subPath),
			Action:    fn.Name,
			File:      filePath,
			Line:      fnLine,
		})
	}

	return out
}

// ---------------------------------------------------------------------------
// Small scanner helpers (zero regexp)
// ---------------------------------------------------------------------------

func findUnquotedHeaderEnd(s string) int {
	var (
		quote byte
		depth int
	)

	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				if i+1 < len(s) && s[i+1] == quote {
					i++

					continue
				}

				quote = 0
			}

			continue
		}

		if c == '"' || c == '\'' {
			quote = c

			continue
		}

		// A struct default among the parameters ends no header.
		switch c {
		case '(':
			depth++
		case ')':
			depth--
		}

		if depth <= 0 && (c == '{' || c == '>') {
			return i
		}
	}

	return -1
}

func skipQuotedLiteral(s string, i, line int) (nextIdx, nextLine int) {
	q := s[i]

	i++
	for i < len(s) {
		if s[i] == '\n' {
			line++
			i++

			continue
		}

		if s[i] == q {
			if i+1 < len(s) && s[i+1] == q {
				i += 2

				continue
			}

			return i + 1, line
		}

		i++
	}

	return i, line
}

func skipSpaceAndComments(s string, i, line int) (nextIdx, nextLine int) {
	n := len(s)
	for i < n {
		c := s[i]
		if c == '\n' {
			line++
			i++

			continue
		}

		if c == ' ' || c == '\t' || c == '\r' {
			i++

			continue
		}

		if c == '/' && i+1 < n && s[i+1] == '/' {
			for i < n && s[i] != '\n' {
				i++
			}

			continue
		}

		if c == '/' && i+1 < n && s[i+1] == '*' {
			i += 2
			for i+1 < n && (s[i] != '*' || s[i+1] != '/') {
				if s[i] == '\n' {
					line++
				}

				i++
			}

			if i+1 < n {
				i += 2
			} else {
				if i < n && s[i] == '\n' {
					line++
				}

				i = n
			}

			continue
		}

		break
	}

	return i, line
}

func readCallArgs(s string, openParen, line int) (args []string, closeIdx, endLine int) {
	n := len(s)
	i := openParen + 1
	depth := 1
	argStart := i

	for i < n && depth > 0 {
		c := s[i]
		if c == '\n' {
			line++
			i++

			continue
		}

		if c == '"' || c == '\'' {
			i, line = skipQuotedLiteral(s, i, line)

			continue
		}

		// An apostrophe in a comment opens no string.
		if c == '/' && i+1 < n && (s[i+1] == '/' || s[i+1] == '*') {
			i, line = skipSpaceAndComments(s, i, line)

			continue
		}

		if c == '(' || c == '[' || c == '{' {
			depth++
			i++

			continue
		}

		if c == ')' || c == ']' || c == '}' {
			depth--
			if depth == 0 {
				seg := argumentText(s, argStart, i)
				if seg != "" {
					args = append(args, seg)
				}

				return args, i, line
			}

			i++

			continue
		}

		if c == ',' && depth == 1 {
			args = append(args, argumentText(s, argStart, i))
			argStart = i + 1
		}

		i++
	}

	return nil, -1, line
}

// argumentText is the argument written at s[from:to], past any comment before it.
func argumentText(s string, from, to int) string {
	start, _ := skipSpaceAndComments(s[:to], from, 0)

	return strings.TrimSpace(s[start:to])
}

func firstStringArg(args []string, namedKey string) string {
	if namedKey != "" {
		if v := namedStringArg(args, namedKey); v != "" {
			return v
		}
	}

	if len(args) == 0 {
		return ""
	}

	return extractLeadingQuoted(args[0])
}

func namedStringArg(args []string, key string) string {
	for _, a := range args {
		eq := strings.IndexByte(a, '=')
		if eq <= 0 {
			continue
		}

		k := strings.TrimSpace(a[:eq])
		if strings.EqualFold(k, key) {
			return extractLeadingQuoted(strings.TrimSpace(a[eq+1:]))
		}
	}

	return ""
}

func extractLeadingQuoted(s string) string {
	if len(s) < 2 || (s[0] != '"' && s[0] != '\'') {
		return ""
	}

	q := s[0]
	for i := 1; i < len(s); i++ {
		if s[i] == q {
			if i+1 < len(s) && s[i+1] == q {
				i++

				continue
			}

			return s[1:i]
		}
	}

	return ""
}

// extractAttrValue is the value of attribute attrName in header, or "". What a
// string or a comment says is not an attribute.
func extractAttrValue(header, attrName string) string {
	for i := 0; i < len(header); {
		if next := parser.SkipOpaque(header, i); next > i {
			i = next

			continue
		}

		if !lex.IsIdent(header[i]) {
			i++

			continue
		}

		start := i
		for i < len(header) && lex.IsIdent(header[i]) {
			i++
		}

		if !strings.EqualFold(header[start:i], attrName) {
			continue
		}

		j := lex.SkipSpace(header, i)
		if j >= len(header) || header[j] != '=' {
			continue
		}

		j = lex.SkipSpace(header, j+1)
		if j >= len(header) {
			return ""
		}

		if header[j] == '"' || header[j] == '\'' {
			return extractLeadingQuoted(header[j:])
		}
		// Unquoted attribute token
		end := j
		for end < len(header) && !lex.IsRegexpSpace(header[end]) && header[end] != '>' && header[end] != '{' {
			end++
		}

		return header[j:end]
	}

	return ""
}
