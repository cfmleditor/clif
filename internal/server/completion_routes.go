package server

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	routepkg "github.com/cfmleditor/clif/internal/route"
)

type routeCompMode uint8

const (
	routeCompNone routeCompMode = iota
	routeCompAny
	routeCompView
	routeCompAction
	routeCompNamed
	routeCompControllerName
	routeCompActionForController
)

type routeCompCtx struct {
	file       string // the document the string is in
	function   string // the call it is given to, lowercased
	mode       routeCompMode
	prefix     string
	controller string // populated for Wheels controller="users", action="|"
	quoteStart int    // byte column on cursor line where string content starts, or -1
}

// routeActionFunctions are framework route calls whose primary string argument
// is a handler.action / controller.action event (or named route).
var routeActionFunctions = map[string]bool{
	"relocate":     true,
	"setnextevent": true,
	"runevent":     true,
	"redirect":     true,
	"redirectto":   true,
	"buildlink":    true,
	"buildurl":     true,
	"to":           true,
	"linkto":       true,
	"buttonto":     true,
	"startformtag": true,
	"urlfor":       true,
}

var routeLifecycleMethods = map[string]bool{
	"init":                true,
	"config":              true,
	"prehandler":          true,
	"posthandler":         true,
	"aroundhandler":       true,
	"onmissingaction":     true,
	"onerror":             true,
	"oninvalidhttpmethod": true,
	"onmissingmethod":     true,
}

type stringCompContexts struct {
	methods []protocol.CompletionItem // a method the string names
	named   []protocol.CompletionItem // a component or a layout a framework finds by its name
	comp    componentPathCtx
	tmpl    templatePathCtx
	route   routeCompCtx
	setting settingCompCtx
}

// completionStringContexts detects when the cursor sits inside a literal string
// argument for a component path, route, or framework setting.
func (s *Server) completionStringContexts(
	content string,
	params *protocol.CompletionParams,
	cc *completionContext,
	hasDoc, inDocBlock bool,
) stringCompContexts {
	if !hasDoc || inDocBlock {
		return stringCompContexts{}
	}

	var out stringCompContexts
	if !cc.inHashExpr {
		out.comp = componentPathContext(content, int(params.Position.Line), cc.char, cc)
	}

	if out.comp.kind == componentPathNone && !cc.inHashExpr {
		if out.named = s.namedItems(content, params.TextDocument.URI, params.Position, cc.char); len(out.named) > 0 {
			return out
		}

		if out.methods = s.namedMethodItems(content, params.TextDocument.URI, int(params.Position.Line), cc.char); len(out.methods) > 0 {
			return out
		}
	}

	if out.comp.kind == componentPathNone {
		if out.tmpl = s.templatePathContext(content, params, cc); out.tmpl.ok {
			return out
		}
	}

	if out.comp.kind == componentPathNone && s.Features.Routes && s.Routes.Enabled() {
		out.route = routeCompletionContext(content, int(params.Position.Line), cc.char, cc, &s.Routes)
		out.route.file = cfpath.FromURI(string(params.TextDocument.URI))
	}

	if out.comp.kind == componentPathNone && out.route.mode == routeCompNone {
		out.setting = s.settingCompletionContext(content, int(params.Position.Line), cc.char)
	}

	return out
}

func routeCompletionContext(content string, line, char int, cc *completionContext, cfg *routepkg.Config) routeCompCtx {
	if cfg == nil || !cfg.Enabled() {
		return routeCompCtx{}
	}

	if ctx := routeFunctionCallContext(content, line, char, cfg); ctx.mode != routeCompNone {
		return ctx
	}

	if cc.inAttrValue {
		if ctx := routeAttrOrQueryContext(content, line, char, cfg); ctx.mode != routeCompNone {
			return ctx
		}
	}

	return routeCompCtx{}
}

func routeFunctionCallContext(content string, line, char int, cfg *routepkg.Config) routeCompCtx {
	if len(cfg.Functions) == 0 {
		return routeCompCtx{}
	}

	textBefore := parser.TextBeforeCursor(content, line, char)

	openParen, fnName := openRouteCall(textBefore, cfg.Functions)
	if openParen < 0 {
		return routeCompCtx{}
	}

	argsText := textBefore[openParen+1:]

	prefix, ok := openQuotePrefix(argsText)
	if !ok || strings.ContainsRune(prefix, '#') {
		return routeCompCtx{}
	}

	argName, argIdx, siblingCtrl := inspectRouteCallArgs(argsText)
	mode := classifyRouteCallArg(strings.ToLower(fnName), strings.ToLower(argName), argIdx, siblingCtrl)

	if mode == routeCompNone {
		return routeCompCtx{}
	}

	quoteStart := -1
	if !strings.ContainsRune(prefix, '\n') {
		quoteStart = char - len(prefix)
	}

	return routeCompCtx{
		function:   strings.ToLower(fnName),
		mode:       mode,
		prefix:     prefix,
		controller: siblingCtrl,
		quoteStart: quoteStart,
	}
}

func classifyRouteCallArg(lowerFn, lowerArg string, argIdx int, siblingCtrl string) routeCompMode {
	switch lowerArg {
	case "view", "template", "partial":
		return routeCompView
	case "event", "to", "target":
		return routeCompAction
	case "route":
		return routeCompNamed
	case "controller":
		return routeCompControllerName
	case "action":
		if siblingCtrl != "" {
			return routeCompActionForController
		}

		return routeCompAction
	case "":
		if argIdx != 0 {
			return routeCompNone
		}

		if lowerFn == "urlfor" {
			return routeCompNamed // Wheels' first argument is a route's name
		}

		if routepkg.NamesView(lowerFn) {
			return routeCompView
		}

		if routeActionFunctions[lowerFn] {
			return routeCompAction
		}

		return routeCompAny
	default:
		return routeCompNone
	}
}

func routeAttrOrQueryContext(content string, line, char int, cfg *routepkg.Config) routeCompCtx {
	textBefore := parser.TextBeforeCursor(content, line, char)

	lastOpen := strings.LastIndexByte(textBefore, '<')
	if lastOpen < 0 {
		return routeCompCtx{}
	}

	afterOpen := textBefore[lastOpen:]

	prefix, ok := openQuotePrefix(afterOpen)
	if !ok || strings.ContainsRune(prefix, '#') {
		return routeCompCtx{}
	}

	// Check URL query parameter inside href/action/etc.: `?event=...` or `&event=...`
	if len(cfg.QueryParams) > 0 {
		if qPrefix, matched := queryParamPrefix(prefix, cfg.QueryParams); matched {
			quoteStart := -1
			if !strings.ContainsRune(qPrefix, '\n') {
				quoteStart = char - len(qPrefix)
			}

			return routeCompCtx{
				mode:       routeCompAction,
				prefix:     qPrefix,
				quoteStart: quoteStart,
			}
		}
	}

	attrName := parser.FindCurrentAttr(content, line, char)
	if attrName != "" && containsFoldSlice(cfg.Attributes, attrName) {
		quoteStart := -1
		if !strings.ContainsRune(prefix, '\n') {
			quoteStart = char - len(prefix)
		}

		return routeCompCtx{
			mode:       routeCompAny,
			prefix:     prefix,
			quoteStart: quoteStart,
		}
	}

	return routeCompCtx{}
}

func queryParamPrefix(attrPrefix string, params []string) (string, bool) {
	qIdx := strings.LastIndexAny(attrPrefix, "?&")
	if qIdx < 0 {
		return "", false
	}

	segment := attrPrefix[qIdx+1:]
	if strings.HasPrefix(strings.ToLower(segment), "amp;") {
		segment = segment[4:]
	}

	eq := strings.IndexByte(segment, '=')
	if eq <= 0 {
		return "", false
	}

	key := strings.TrimSpace(segment[:eq])
	if !containsFoldSlice(params, key) {
		return "", false
	}

	return segment[eq+1:], true
}

// maxOpenCalls is how many parentheses back from the cursor openRouteCall
// looks for the call around it.
const maxOpenCalls = 64

// openRouteCall is where the arguments open of the call to one of functions
// that textBefore ends in a string argument of, and its name, or -1. It is read
// from the cursor outwards, since what is before the call says nothing of it:
// an apostrophe in a comment opens no string, and the call may itself be in
// one, action="#urlFor( route = 'user' )#".
func openRouteCall(textBefore string, functions []string) (open int, name string) {
	open = len(textBefore)

	for range maxOpenCalls {
		if open = strings.LastIndexByte(textBefore[:open], '('); open < 0 {
			break
		}

		if name = identBeforeIndex(textBefore, open); containsFoldSlice(functions, name) && endsInArgument(textBefore[open+1:]) {
			return open, name
		}
	}

	return -1, ""
}

// endsInArgument reports whether args, what follows a call's parenthesis, ends
// in a string that is an argument of that call and of none inside it.
func endsInArgument(args string) bool {
	depth := 0

	for i := 0; i < len(args); {
		next := parser.SkipOpaque(args, i)
		if next < 0 {
			return depth == 0
		}

		if next > i {
			i = next

			continue
		}

		switch args[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		}

		if depth < 0 {
			return false
		}

		i++
	}

	return false
}

func findUnclosedParen(s string) int {
	var (
		stack []int
		quote byte
	)

	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				if i+1 < len(s) && s[i+1] == quote {
					i++

					continue
				}

				quote = 0
			}

			continue
		}

		switch ch {
		case '"', '\'':
			quote = ch
		case '(':
			stack = append(stack, i)
		case ')':
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}

	if len(stack) == 0 {
		return -1
	}

	return stack[len(stack)-1]
}

func identBeforeIndex(s string, idx int) string {
	end := idx
	for end > 0 && (s[end-1] == ' ' || s[end-1] == '\t') {
		end--
	}

	start := end
	for start > 0 && lex.IsIdent(s[start-1]) {
		start--
	}

	if start == end {
		return ""
	}

	return s[start:end]
}

// inspectRouteCallArgs inspects argsText (after '(' up to cursor inside an open
// string) and reports the current argument's name (if named), 0-based argument
// index, and any sibling `controller="..."` literal value in the same call.
func inspectRouteCallArgs(argsText string) (curName string, argIdx int, siblingCtrl string) {
	var quote byte

	depth := 0
	segStart := 0

	for i := 0; i < len(argsText); i++ {
		ch := argsText[i]
		if quote != 0 {
			if ch == quote {
				if i+1 < len(argsText) && argsText[i+1] == quote {
					i++

					continue
				}

				quote = 0
			}

			continue
		}

		switch ch {
		case '"', '\'':
			quote = ch
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				if k, v, ok := parseSimpleNamedArg(argsText[segStart:i]); ok && strings.EqualFold(k, "controller") {
					siblingCtrl = v
				}

				argIdx++
				segStart = i + 1
			}
		}
	}

	curSeg := strings.TrimSpace(argsText[segStart:])
	if eq := strings.IndexAny(curSeg, "=:"); eq > 0 {
		name := strings.TrimSpace(curSeg[:eq])
		if isSimpleIdent(name) {
			curName = name
		}
	}

	return curName, argIdx, siblingCtrl
}

func parseSimpleNamedArg(seg string) (name, val string, ok bool) {
	seg = strings.TrimSpace(seg)

	eq := strings.IndexAny(seg, "=:")
	if eq <= 0 {
		return "", "", false
	}

	name = strings.TrimSpace(seg[:eq])
	if !isSimpleIdent(name) {
		return "", "", false
	}

	rhs := strings.TrimSpace(seg[eq+1:])
	if len(rhs) >= 2 && (rhs[0] == '"' || rhs[0] == '\'') && rhs[len(rhs)-1] == rhs[0] {
		return name, rhs[1 : len(rhs)-1], true
	}

	return "", "", false
}

func isSimpleIdent(s string) bool {
	if s == "" || !lex.IsWordStart(s[0]) {
		return false
	}

	for i := 1; i < len(s); i++ {
		if !lex.IsIdent(s[i]) {
			return false
		}
	}

	return true
}

func containsFoldSlice(list []string, target string) bool {
	for _, s := range list {
		if strings.EqualFold(s, target) {
			return true
		}
	}

	return false
}

// routeCompletionItems enumerates and filters route candidates for rctx.
func (s *Server) routeCompletionItems(pos protocol.Position, content string, rctx *routeCompCtx) []protocol.CompletionItem {
	r := s.routeResolver()
	if r == nil {
		return nil
	}

	candidates := s.collectRouteCandidates(r, rctx)
	if len(candidates) == 0 {
		return nil
	}

	lowerPrefix := strings.ToLower(rctx.prefix)

	var matched []routepkg.Candidate

	for i := range candidates {
		c := &candidates[i]
		if lowerPrefix == "" || strings.Contains(strings.ToLower(c.Value), lowerPrefix) {
			matched = append(matched, *c)
		}
	}

	if len(matched) == 0 {
		return nil
	}

	sort.Slice(matched, func(i, j int) bool {
		pi := strings.HasPrefix(strings.ToLower(matched[i].Value), lowerPrefix)

		pj := strings.HasPrefix(strings.ToLower(matched[j].Value), lowerPrefix)
		if pi != pj {
			return pi
		}

		if matched[i].Kind != matched[j].Kind {
			return matched[i].Kind < matched[j].Kind
		}

		return strings.ToLower(matched[i].Value) < strings.ToLower(matched[j].Value)
	})

	const maxRouteCompletions = 200
	if len(matched) > maxRouteCompletions {
		matched = matched[:maxRouteCompletions]
	}

	var editRange *protocol.Range

	if rctx.quoteStart >= 0 {
		lineText := routeLineAt(content, int(pos.Line))
		startCol := conv.Uint32(lex.UTF16Len(lineText[:min(rctx.quoteStart, len(lineText))]))
		rng := protocol.Range{
			Start: protocol.Position{Line: pos.Line, Character: startCol},
			End:   pos,
		}
		editRange = &rng
	}

	items := make([]protocol.CompletionItem, 0, len(matched))

	for i := range matched {
		c := &matched[i]

		kind := protocol.CompletionItemKindReference

		switch c.Kind {
		case routepkg.CandidateController:
			kind = protocol.CompletionItemKindMethod
		case routepkg.CandidateView:
			kind = protocol.CompletionItemKindFile
		case routepkg.CandidateControllerName:
			kind = protocol.CompletionItemKindClass
		case routepkg.CandidateNamedRoute:
			kind = protocol.CompletionItemKindReference
		}

		rank := "1"
		if strings.HasPrefix(strings.ToLower(c.Value), lowerPrefix) {
			rank = "0"
		}

		item := protocol.CompletionItem{
			Label:    c.Value,
			Kind:     kind,
			Detail:   optStr(c.Detail),
			SortText: optStr(rank + strings.ToLower(c.Value)),
		}

		if editRange != nil {
			item.TextEdit = &protocol.TextEdit{
				Range:   *editRange,
				NewText: c.Value,
			}
		}

		items = append(items, item)
	}

	return items
}

func (s *Server) collectRouteCandidates(r *routepkg.Resolver, rctx *routeCompCtx) []routepkg.Candidate {
	var out []routepkg.Candidate

	seen := map[string]bool{}
	add := func(c routepkg.Candidate) {
		k := strings.ToLower(c.Value)
		if k == "" || seen[k] {
			return
		}

		seen[k] = true

		out = append(out, c)
	}

	switch rctx.mode {
	case routeCompView:
		useDot := strings.Contains(rctx.prefix, ".") && !strings.Contains(rctx.prefix, "/")
		for _, c := range s.enumerateViewCandidates(r, rctx.file, rctx.function, useDot) {
			add(c)
		}
	case routeCompAction:
		if r.Config.ControllerActions {
			// The controller that is left out is the file's own.
			for _, c := range s.enumerateActionsForController(r, rctx.file, routepkg.Section(rctx.file)) {
				add(c)
			}

			break
		}

		for _, c := range s.enumerateControllerCandidates(r, rctx.file, false) {
			add(c)
		}

		for _, c := range s.enumerateNamedRouteCandidates(r, rctx.file) {
			add(c)
		}
	case routeCompNamed:
		for _, c := range s.enumerateNamedRouteCandidates(r, rctx.file) {
			add(c)
		}
	case routeCompControllerName:
		for _, c := range s.enumerateControllerCandidates(r, rctx.file, true) {
			add(c)
		}
	case routeCompActionForController:
		for _, c := range s.enumerateActionsForController(r, rctx.file, rctx.controller) {
			add(c)
		}
	case routeCompAny:
		for _, c := range s.enumerateControllerCandidates(r, rctx.file, false) {
			add(c)
		}

		for _, c := range s.enumerateViewCandidates(r, rctx.file, "", true) {
			add(c)
		}

		for _, c := range s.enumerateNamedRouteCandidates(r, rctx.file) {
			add(c)
		}
	case routeCompNone:
	}

	return out
}

// applicationDirs is the folders the application of file may keep its
// controllers and views in, the nearest first: those above it, the app/ folder
// of each, which Wheels 3 has, and the workspace's roots. A project's own rules
// are written from its roots.
func (s *Server) applicationDirs(r *routepkg.Resolver, file string) []string {
	roots := s.searchRoots()
	if !r.Config.PerApplication {
		return roots
	}

	above := append(r.Applications(file), roots...)
	dirs := make([]string, 0, 2*len(above))

	for _, dir := range above {
		dirs = append(dirs, dir, filepath.Join(dir, "app"))
	}

	return dirs
}

// wheelsViewName is how a Wheels function names the view at path below
// views/, `users/_row`, from a file of the controller own: a partial without
// its underscore, one of the controller's own by its name alone, and any other
// from the views folder. It is "" where the function shows no such view.
func wheelsViewName(path, function, own string) string {
	folder, name := "", path
	if before, after, found := strings.CutLast(path, "/"); found {
		folder, name = before, after
	}

	partial := strings.HasPrefix(name, "_")
	if function != "" && partial != strings.HasSuffix(function, "partial") {
		return ""
	}

	name = strings.TrimPrefix(name, "_")

	switch {
	case own != "" && strings.EqualFold(folder, own):
		return name
	case own != "" && len(folder) > len(own) && folder[len(own)] == '/' && strings.EqualFold(folder[:len(own)], own):
		return folder[len(own)+1:] + "/" + name
	case folder == "":
		return "/" + name
	default:
		return "/" + folder + "/" + name
	}
}

func (s *Server) enumerateControllerCandidates(r *routepkg.Resolver, file string, namesOnly bool) []routepkg.Candidate {
	cfg, roots := &r.Config, s.applicationDirs(r, file)
	if len(roots) == 0 || s.index == nil {
		return nil
	}

	var specs []controllerSpec

	for _, rule := range cfg.Controllers {
		if p, n, ok := routepkg.ControllerRulePrefix(rule); ok {
			specs = append(specs, controllerSpec{prefix: strings.ToLower(p), segCount: n})
		}
	}

	if len(specs) == 0 {
		return nil
	}

	var out []routepkg.Candidate

	resolver := s.getResolver()

	for _, u := range s.index.ComponentFiles() {
		p := fileuri.Path(u)

		if cfg.PerApplication && !namesOnly {
			if module, handler, ok := resolver.ModuleOfHandler(p); ok {
				out = append(out, s.actionCandidates(u, p, module+":"+handler, "handlers."+handler)...)

				continue
			}
		}

		for _, root := range roots {
			rest, dotPath := controllerNamed(p, root, specs)
			if rest == "" {
				continue
			}

			if cfg.ControllerActions && strings.EqualFold(rest, "Controller") {
				break // what a Wheels application's controllers extend
			}

			if namesOnly {
				out = append(out, routepkg.Candidate{
					Value:  rest,
					Kind:   routepkg.CandidateControllerName,
					Detail: dotPath,
					Path:   p,
				})
			} else {
				out = append(out, s.actionCandidates(u, p, rest, dotPath)...)
			}

			break
		}
	}

	return out
}

// controllerSpec is where a rule looks for controllers, `controllers.`, and how
// many folders and a name are below it.
type controllerSpec struct {
	prefix   string
	segCount int
}

// controllerNamed is what a route calls the component at path, `admin.orders`,
// where one of specs finds it below root, and its dotted path from there.
func controllerNamed(path, root string, specs []controllerSpec) (name, dotPath string) {
	dotPath = relativeComponentDotPath(path, []string{root})

	for _, sp := range specs {
		if lex.HasPrefixFold(dotPath, sp.prefix) && strings.Count(dotPath[len(sp.prefix):], ".")+1 == sp.segCount {
			return dotPath[len(sp.prefix):], dotPath
		}
	}

	return "", ""
}

// offeredAction reports whether a route may run fn: a private method is the
// controller's own, and the framework calls some others itself.
func offeredAction(fn *parser.FunctionDef) bool {
	return !fn.Private && !fn.Generated && !routeLifecycleMethods[strings.ToLower(fn.Name)]
}

// actionCandidates offers each action of the controller u, at path, written
// after route, with component its name in the detail.
func (s *Server) actionCandidates(u uri.URI, path, route, component string) []routepkg.Candidate {
	fns := s.index.FunctionsForFile(u)
	out := make([]routepkg.Candidate, 0, len(fns))

	for _, fn := range fns {
		if !offeredAction(fn) {
			continue
		}

		out = append(out, routepkg.Candidate{
			Value:  route + "." + fn.Name,
			Kind:   routepkg.CandidateController,
			Detail: component + "." + fn.Name + "()",
			Path:   path,
			Method: fn.Name,
		})
	}

	return out
}

func (s *Server) enumerateActionsForController(r *routepkg.Resolver, file, ctrlName string) []routepkg.Candidate {
	if ctrlName == "" {
		return nil
	}

	roots := s.applicationDirs(r, file)

	var out []routepkg.Candidate

	seen := map[string]bool{}

	for _, rule := range r.Config.Controllers {
		prefix, _, ok := routepkg.ControllerRulePrefix(rule)
		if !ok {
			continue
		}

		comp := prefix + strings.ReplaceAll(strings.Trim(ctrlName, "/"), "/", ".")

		cfcPath := controllerFile(r, comp, roots)
		if cfcPath == "" {
			continue
		}

		for _, fn := range s.getResolver().EnsureIndexed(cfcPath) {
			lower := strings.ToLower(fn.Name)
			if !offeredAction(fn) || seen[lower] {
				continue
			}

			seen[lower] = true

			out = append(out, routepkg.Candidate{
				Value:  fn.Name,
				Kind:   routepkg.CandidateController,
				Detail: comp + "." + fn.Name + "()",
				Path:   cfcPath,
				Method: fn.Name,
			})
		}
	}

	return out
}

func (s *Server) enumerateViewCandidates(r *routepkg.Resolver, file, function string, dotSep bool) []routepkg.Candidate {
	cfg, roots := &r.Config, s.applicationDirs(r, file)
	if len(roots) == 0 {
		return nil
	}

	type viewSpec struct {
		prefix   string
		ext      string
		segCount int
	}

	var specs []viewSpec

	for _, rule := range cfg.Views {
		if p, ext, n, ok := routepkg.ViewRulePrefix(rule); ok {
			specs = append(specs, viewSpec{
				prefix:   strings.TrimSuffix(filepath.ToSlash(p), "/"),
				ext:      strings.ToLower(ext),
				segCount: n,
			})
		}
	}

	if len(specs) == 0 {
		return nil
	}

	var out []routepkg.Candidate

	const maxFiles = 2048

	for _, root := range roots {
		visitedDirs := map[string]bool{}

		for _, sp := range specs {
			if sp.prefix == "" || visitedDirs[sp.prefix] {
				continue
			}

			visitedDirs[sp.prefix] = true
			dir := filepath.Join(root, filepath.FromSlash(sp.prefix))

			info, err := os.Stat(dir)
			if err != nil || !info.IsDir() {
				continue
			}

			_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, walkErr error) error {
				if walkErr != nil {
					return nil //nolint:nilerr // skip unreadable view subdirectories
				}

				if d.IsDir() {
					if strings.HasPrefix(d.Name(), ".") {
						return filepath.SkipDir
					}

					return nil
				}

				if len(out) >= maxFiles {
					return filepath.SkipAll
				}

				if !strings.EqualFold(filepath.Ext(p), sp.ext) {
					return nil
				}

				rel, err := filepath.Rel(dir, p)
				if err != nil {
					return nil //nolint:nilerr // skip files outside view root
				}

				relSlash := filepath.ToSlash(rel)
				noExt := relSlash[:len(relSlash)-len(sp.ext)]

				val := noExt

				switch {
				case cfg.ControllerActions:
					if val = wheelsViewName(noExt, function, routepkg.Section(file)); val == "" {
						return nil
					}
				case dotSep:
					val = strings.ReplaceAll(noExt, "/", ".")
				}

				out = append(out, routepkg.Candidate{
					Value:  val,
					Kind:   routepkg.CandidateView,
					Detail: sp.prefix + "/" + relSlash,
					Path:   p,
				})

				return nil
			})
		}
	}

	return out
}

func (s *Server) enumerateNamedRouteCandidates(r *routepkg.Resolver, file string) []routepkg.Candidate {
	routes := s.workspaceDeclarativeRoutes()

	named, _ := r.NamedRoutes(file)
	routes = append(routes, named...)

	var out []routepkg.Candidate

	for i := range routes {
		dr := &routes[i]
		if dr.Name == "" {
			continue
		}

		detail := dr.Method + " " + dr.Pattern
		if dr.Handler != "" {
			detail += " -> " + dr.Handler
			if dr.Action != "" {
				detail += "." + dr.Action
			}
		}

		out = append(out, routepkg.Candidate{
			Value:  dr.Name,
			Kind:   routepkg.CandidateNamedRoute,
			Detail: detail,
			Path:   dr.File,
		})
	}

	return out
}

// workspaceDeclarativeRoutes scans config/Router.cfc files across workspace
// roots for ColdBox declarative routes (including named `.as("...")` routes).
func (s *Server) workspaceDeclarativeRoutes() []routepkg.DeclarativeRoute {
	var out []routepkg.DeclarativeRoute

	seen := map[string]bool{}

	for _, root := range s.searchRoots() {
		for _, rel := range []string{"config/Router.cfc", "config/Routes.cfc"} {
			p := filepath.Join(root, filepath.FromSlash(rel))
			if seen[p] {
				continue
			}

			seen[p] = true

			var content string
			if doc, ok := s.getDocument(cfpath.ToURI(p)); ok {
				content = doc
			} else if text, err := s.readDiskFile(p); err == nil {
				content = text
			} else {
				continue
			}

			out = append(out, routepkg.ScanDeclarativeRoutes(p, content)...)
		}
	}

	return out
}

func relativeComponentDotPath(absPath string, roots []string) string {
	if !strings.EqualFold(filepath.Ext(absPath), ".cfc") {
		return ""
	}

	var best string

	for _, root := range roots {
		rel, ok := cfpath.Under(absPath, root)
		if !ok {
			continue
		}

		if best == "" || len(rel) < len(best) {
			best = rel
		}
	}

	if best == "" {
		return ""
	}

	noExt := best[:len(best)-len(filepath.Ext(best))]

	return strings.ReplaceAll(filepath.ToSlash(noExt), "/", ".")
}

func routeLineAt(content string, target int) string {
	if target < 0 {
		return ""
	}

	return parser.LineTextAt(content, target)
}
