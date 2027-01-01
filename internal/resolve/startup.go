package resolve

import (
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/cfmleditor/clif/internal/abspath"
	"github.com/cfmleditor/clif/internal/docs"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
)

// A shared-scope variable — REQUEST.context, SERVER.kernel — is set up once,
// usually by a template the application's Application.cfc includes, and read
// everywhere else. The calling file then has no assignment of its own to type
// it by, and neither has anything it extends. In acmeweb, bootstrap.cfm holds
// `REQUEST.context = REQUEST.kernel.getContextObject()`, included by each
// application's Application.cfc; 6,013 calls on REQUEST.context depended on a
// componentResolver matching the name, and 5,321 of them sit under an
// Application.cfc that includes that template.
//
// The lookup here reads those templates' assignments and types the right-hand
// side itself: a created component, or a chain on another shared variable (or
// on something a componentResolver names), walked through each hop's return
// type. It does not go back through canResolveCall, so its recursion is its
// own and bounded by a visited set, and its answer is the same whichever
// goroutine asks first.

// maxStartupTemplates bounds the include walk from one Application.cfc.
const maxStartupTemplates = 64

// sharedScopes are the scopes a startup template's assignments are visible in
// from other files.
var sharedScopes = []string{"request", "session", "application", "server"}

// tagSharedAssignIndex reads a <cfset> that writes a shared scope at the start
// of s, a tag parser.CFTags found, so one in a comment is none. It answers as
// FindStringSubmatchIndex of the expression it replaced did,
//
//	(?i)^<cfset\s+(request|session|application|server)\.([A-Za-z_$][\w$]*)\s*=
//
// the indexes of the whole match and of the scope and the name, or nil.
func tagSharedAssignIndex(s string) []int {
	const head = "<cfset"

	if !lex.HasPrefixFold(s, head) {
		return nil
	}

	i := lex.SkipRegexpSpace(s, len(head))
	if i == len(head) {
		return nil
	}

	scopeEnd := -1

	for _, scope := range sharedScopes {
		if end := i + len(scope); lex.HasPrefixFold(s[i:], scope) && end < len(s) && s[end] == '.' {
			scopeEnd = end

			break
		}
	}

	if scopeEnd < 0 {
		return nil
	}

	nameStart := scopeEnd + 1
	if nameStart >= len(s) || (!lex.IsWordStart(s[nameStart]) && s[nameStart] != '$') {
		return nil
	}

	nameEnd := nameStart + 1
	for nameEnd < len(s) {
		if lex.IsIdent(s[nameEnd]) {
			nameEnd++

			continue
		}

		if s[nameEnd] == '.' && nameEnd+1 < len(s) && (lex.IsWordStart(s[nameEnd+1]) || s[nameEnd+1] == '$') {
			nameEnd += 2

			continue
		}

		break
	}

	eq := lex.SkipRegexpSpace(s, nameEnd)
	if eq >= len(s) || s[eq] != '=' {
		return nil
	}

	return []int{0, eq + 1, i, scopeEnd, nameStart, nameEnd}
}

// componentFromConstruction returns the component as the resolver tracks it
// for a createObject( "component", name ) construction: the dot path
// resolved through the mappings, or the calling directory's own file when
// the name has no dot — an unqualified name is its sibling in CFML. Empty
// when neither resolves, and the chain stays dynamic.
func (r *Resolver) componentFromConstruction(name, baseDir string) string {
	if strings.ContainsAny(name, "./\\") {
		if r.ComponentPath(name, baseDir) != "" {
			return name
		}

		return ""
	}

	if r.ComponentPath(name, baseDir) != "" {
		return name
	}

	file := filepath.Join(baseDir, name+".cfc")
	if abspath.Rooted(file) {
		if info, err := r.fs().Stat(file); err == nil && !info.IsDir() {
			return file
		}
	}

	return ""
}

// unboundChainHop answers a bare chain whose first hop names nothing the
// file declares: a shadowed builtin, a missing base, a builtin's known
// return, a createObject construction, or a plain builtin's dynamic value.
// ok reports there is an answer; the caller supplies its own "not found"
// reason otherwise.
func (r *Resolver) unboundChainHop(first, expression string, call *parser.CallSite, pr *parser.ParseResult, baseDir string, tr *callTrace) (string, bool) {
	if call.Own == parser.OwnNone && r.builtinCallShadowed(first, call.Line, call.Caller, pr) {
		if made := r.localFactory(pr, first, call.Line, call.Caller, baseDir, 0); made != "" {
			tr.addf("%q is a function this one holds in a variable, which returns %q", first, made)

			rest := *call
			rest.Own = parser.OwnNone
			rest.Chain = call.Chain[1:]
			rest.Component = made

			return r.canResolveCall(&rest, pr, baseDir, tr), true
		}

		return "variable '" + first + "' has no component ref", true
	}

	if r.fileExtends(pr) != "" {
		if base, implied := r.fileMissingBase(pr, baseDir); base != "" {
			if implied {
				tr.addf("the framework base %s implies does not resolve (%s) — the chain is dynamic", r.fileExtends(pr), base)
				tr.hit(TargetDynamic, "", nil)

				return "", true
			}

			return MissingBaseReason(base), true
		}
	}

	if call.Own != parser.OwnNone {
		return "", false
	}

	if ret := r.BuiltinReturnLookup(first); ret != "" {
		rest := *call
		rest.Own = parser.OwnNone
		rest.Chain = call.Chain[1:]
		rest.Component = ret

		return r.canResolveCall(&rest, pr, baseDir, tr), true
	}

	if ret := r.boxLangReturn(pr, call, first); ret != "" {
		rest := *call
		rest.Own = parser.OwnNone
		rest.Chain = call.Chain[1:]
		rest.Component = ret

		return r.canResolveCall(&rest, pr, baseDir, tr), true
	}

	if unresolved, ok := r.resolveCreatedChain(first, expression, call, pr, baseDir, tr); ok {
		return unresolved, true
	}

	if isGlobalReduceBuiltin(first) {
		beforeByte := 0
		if call.HasSpan {
			beforeByte = int(call.StartByte)
		}

		args := ""
		if _, parsed, ok := callChain(expression); ok && len(parsed) == 1 {
			args = parsed[0].args
		} else if call.HasSpan {
			if recvExpr := receiverExprBeforeDot(r.owner().fileTokens(pr), pr.Content, int(call.StartByte)); recvExpr != "" {
				if _, parsed, ok := callChain(recvExpr); ok && len(parsed) >= 1 && strings.EqualFold(parsed[0].name, first) {
					args = parsed[0].args
				}
			}
		}

		if ret := r.reduceResult(args, 2, call.Line, beforeByte, call.Caller, pr, baseDir, 0); ret != "" {
			tr.addf("%q returns %q: its initial value or what its callback returns", first, ret)

			rest := *call
			rest.Own = parser.OwnNone
			rest.Chain = call.Chain[1:]
			rest.Component = ret

			return r.canResolveCall(&rest, pr, baseDir, tr), true
		}
	}

	if docs.IsBuiltinFunction(first) {
		tr.addf("%q is a built-in function — the chain on what it returns is dynamic", first)
		tr.hit(TargetDynamic, "", nil)

		return "", true
	}

	return "", false
}

// resolveCreatedChain continues a bare chain whose first hop is a
// createObject( "component", "path" ) construction: the created component
// is the receiver of the rest of the chain. ok reports the chain was
// typed this way and the answer is final.
func (r *Resolver) resolveCreatedChain(first, expression string, call *parser.CallSite, pr *parser.ParseResult, baseDir string, tr *callTrace) (string, bool) {
	if !strings.EqualFold(first, "createObject") {
		return "", false
	}

	m := createdComponent(expression)
	if m == nil {
		return "", false
	}

	comp := r.componentFromConstruction(m[1], baseDir)
	if comp == "" {
		return "", false
	}

	tr.addf("constructed %q — the chain continues on the component", displayComponent(comp))

	rest := *call
	rest.Own = parser.OwnNone
	rest.Chain = call.Chain[1:]
	rest.Component = comp

	return r.canResolveCall(&rest, pr, baseDir, tr), true
}

// startupAssign is one shared-scope assignment a startup template makes.
type startupAssign struct {
	key           string // "request.context", lowercased
	rhs           string
	dir           string // the template's directory, for resolving what the RHS names
	factory, bean string
	strict        bool   // populated only by a bounded service-list loop
	anchor        bool   // declaration belongs to a parent outside the application directory
	component     string // source-verified immediate Injector result
}

// splitSharedScope splits "REQUEST.context" or "application.functions.general"
// into its lowercased key, or reports that variable is not a shared-scope path.
func splitSharedScope(variable string) (string, bool) {
	scope, name, ok := strings.Cut(variable, ".")
	if !ok || name == "" || strings.ContainsAny(name, "[(") {
		return "", false
	}

	scope = strings.ToLower(scope)
	if !slices.Contains(sharedScopes, scope) {
		return "", false
	}

	// Reject empty segments like "application..a" or trailing dot "application.a.".
	for seg := range strings.SplitSeq(name, ".") {
		if seg == "" {
			return "", false
		}
	}

	return scope + "." + strings.ToLower(name), true
}

// startupFileFacts is what one startup source states, read from its text
// alone: its shared-scope assignments, its component-body variable
// assignments, its service-list bean bindings and its includes.
type startupFileFacts struct {
	once     sync.Once
	content  string
	shared   []startupAssign
	vars     []parser.StartupVariableAssignment
	beans    []parser.StartupBeanBinding
	includes []string
}

// startupFacts is file's startupFileFacts for content, kept on the owner: a
// workspace's application roots each have a view, each with its own
// startupCache, and their chains share their sources, which every view read,
// parsed and scanned again (Mura's ran to hundreds of parses). An answer is
// used again only for the same text. A caller copies what it changes.
func (r *Resolver) startupFacts(file, content string) *startupFileFacts {
	o := r.owner()

	o.mu.RLock()
	held, ok := o.startupFileFacts[file]
	o.mu.RUnlock()

	if !ok || held.content != content {
		// Views that ask for a source together share one entry and wait on
		// one reading of it: each parsed it, which on a parallel MasaCMS scan
		// was 63 of 112 parses.
		o.mu.Lock()
		if o.startupFileFacts == nil {
			o.startupFileFacts = map[string]*startupFileFacts{}
		}

		held, ok = o.startupFileFacts[file]
		if !ok || held.content != content {
			held = &startupFileFacts{content: content}
			o.startupFileFacts[file] = held
		}
		o.mu.Unlock()
	}

	held.once.Do(func() {
		pr := parser.Parse(cfpath.ToURI(file), content, r.Resolvers)

		held.shared = sharedAssignments(content, filepath.Dir(file))
		held.vars = pr.StartupVariableAssignments()
		held.beans = parser.StartupBeanBindings(content)
		held.includes = pr.Includes()
	})

	return held
}

// startupAssigns returns the shared-scope assignments made by the templates
// the Application.cfc (or .cfm) governing baseDir includes, transitively, and
// by that file itself, then by the configured StartupFiles and what they
// include, in the order they are met. It is cached per application root —
// "" for a file under none, which the configured files still reach — for the
// life of the resolver, which the server drops wherever a path answer may
// have gone stale.
func (r *Resolver) startupAssigns(baseDir string) []startupAssign {
	appDir := r.executionApplication(baseDir)
	if appDir == "" && len(r.StartupFiles) == 0 {
		return nil
	}

	r.mu.RLock()
	got, ok := r.startupCache[appDir]
	r.mu.RUnlock()

	if ok {
		return got
	}

	var (
		out     []startupAssign
		seen    = map[string]bool{}
		anchors = map[string]bool{}
		queue   []string
	)

	if appDir != "" {
		for _, name := range []string{"Application.cfc", "Application.cfm"} {
			queue = append(queue, filepath.Join(appDir, name))
		}
	}

	queue = append(queue, r.configuredStartupFiles()...)

	for len(queue) > 0 && len(seen) < maxStartupTemplates {
		file := queue[0]
		queue = queue[1:]

		if seen[pathKey(file)] {
			continue
		}

		seen[pathKey(file)] = true

		text, err := r.readText(file)
		if err != nil {
			continue
		}

		sources := r.startupSources(file, text)

		for _, source := range sources {
			anchor := anchors[pathKey(file)] || filepath.Dir(source.file) != filepath.Dir(file)
			file, content := source.file, source.content
			facts := r.startupFacts(file, content)
			before := len(out)
			out = append(out, facts.shared...)
			r.bindWheelsStartup(out[before:], content, filepath.Dir(file))

			for _, assignment := range facts.vars {
				out = append(out, startupAssign{key: strings.ToLower(assignment.Variable), rhs: assignment.Expression, dir: filepath.Dir(file), strict: true})
			}

			for _, binding := range facts.beans {
				out = append(out, startupAssign{key: strings.ToLower(binding.Variable), dir: filepath.Dir(file), factory: strings.ToLower(binding.Factory), bean: binding.Bean})
			}

			for i := before; i < len(out); i++ {
				out[i].anchor = anchor
			}

			for _, raw := range facts.includes {
				if target := r.IncludePath(raw, file); target != "" {
					anchors[pathKey(target)] = anchors[pathKey(target)] || anchor
					queue = append(queue, target)
				}
			}
		}
	}

	r.mu.Lock()
	if r.startupCache == nil {
		r.startupCache = map[string][]startupAssign{}
	}

	r.startupCache[appDir] = out
	r.mu.Unlock()

	return out
}

// configuredStartupFiles is StartupFiles as files on disk. An entry that names
// a file is used as it is; one that does not and starts with "/" is a CFML
// template path, resolved as a cfinclude of it would be — through the
// mappings, the workspace folders and a folder named by its first segment —
// so "/acmeweb/packages/acme/core/bootstrap.cfm" is written the way every
// Application.cfc that includes the template writes it, and reads the same
// from any application's config.
func (r *Resolver) configuredStartupFiles() []string {
	out := make([]string, 0, len(r.StartupFiles))

	for _, p := range r.StartupFiles {
		if info, err := r.fs().Stat(p); err == nil && !info.IsDir() {
			out = append(out, p)

			continue
		}

		if !strings.HasPrefix(filepath.ToSlash(p), "/") || len(r.WorkspaceFolders) == 0 {
			continue
		}

		// IncludePath tries the including file's own directory first; a
		// template path from config has no including file, and a leading
		// slash makes that candidate a workspace-folder one anyway.
		if target := r.IncludePath(filepath.ToSlash(p), filepath.Join(r.WorkspaceFolders[0], "startupFiles")); target != "" {
			out = append(out, target)
		}
	}

	return out
}

// maxAssignLen bounds how far one assignment's right-hand side is followed.
const maxAssignLen = 4096

// sharedAssignments finds `SCOPE.name = rhs` in content, in tag and in script
// syntax. The right-hand side may span lines: a call with named arguments is
// written one to a line, and `REQUEST.acmeui = REQUEST.kernel.getToolkit()
// .getAcmeUI( companyCode = …, … )` is the assignment acmeweb's pages depend
// on. It ends at the tag's `>` or the statement's `;`, outside quotes and
// parentheses.
func sharedAssignments(content, dir string) []startupAssign {
	var out []startupAssign

	if parser.IndexFold(content, "<cfset") >= 0 {
		tags := parser.CFTags(content, "cfset")
		for i := range tags {
			m := tagSharedAssignIndex(content[tags[i].Start:])
			if m == nil {
				continue
			}

			for k := range m {
				m[k] += tags[i].Start
			}

			out = appendAssign(out, content, m, '>', dir)
		}
	}

	sc := parser.NewSourceScanner(content)
	previous := parser.Token{}

	for {
		t := sc.NextSkipComments()
		if t.Kind == parser.TokEOF {
			break
		}

		before := previous

		previous = t
		if t.Kind != parser.TokIdent || before.Kind == parser.TokDot || strings.EqualFold(before.Value, "cfset") || !slices.Contains(sharedScopes, strings.ToLower(t.Value)) {
			continue
		}

		cursor := *sc
		if cursor.NextSkipComments().Kind != parser.TokDot {
			continue
		}

		name := cursor.NextSkipComments()
		if name.Kind != parser.TokIdent {
			continue
		}

		keyBuf := strings.Builder{}
		keyBuf.WriteString(t.Value)
		keyBuf.WriteByte('.')
		keyBuf.WriteString(name.Value)

		for cursor.PeekSkipComments().Kind == parser.TokDot {
			cursor.NextSkipComments()

			seg := cursor.NextSkipComments()
			if seg.Kind != parser.TokIdent {
				keyBuf.Reset()

				break
			}

			keyBuf.WriteByte('.')
			keyBuf.WriteString(seg.Value)
		}

		if keyBuf.Len() == 0 || cursor.NextSkipComments().Kind != parser.TokEquals || cursor.PeekSkipComments().Kind == parser.TokEquals {
			continue
		}

		start := cursor.PeekSkipComments().Offset

		if end := scriptValueEnd(&cursor, start); end > start {
			out = append(out, startupAssign{key: strings.ToLower(keyBuf.String()), rhs: strings.TrimSpace(content[start:end]), dir: dir})
		}
	}

	return out
}

// scriptValueEnd is the offset at which the value sc is before, starting at
// start, ends: its statement's semicolon, the line break that ends one without,
// the brace or the tag that closes its block, or the text's end. -1 for one longer than
// maxAssignLen.
func scriptValueEnd(sc *parser.Scanner, start int) int {
	depth, prev := 0, parser.Token{}
	closes := func(t parser.Token) bool {
		return t.Kind == parser.TokLT && sc.PeekSkipComments().Kind == parser.TokSlash // </cfscript>
	}

	for {
		t := sc.NextSkipComments()

		switch {
		case t.Offset-start > maxAssignLen:
			return -1
		case t.Kind == parser.TokEOF,
			depth == 0 && (t.Kind == parser.TokSemicolon || closes(t) || prev.Kind != parser.TokEOF && sc.LineEndsStatement(prev, t)):
			return t.Offset
		}

		switch t.Kind {
		case parser.TokLParen, parser.TokLBracket, parser.TokLBrace:
			depth++
		case parser.TokRParen, parser.TokRBracket, parser.TokRBrace:
			if depth == 0 {
				return t.Offset
			}

			depth--
		default:
		}

		prev = t
	}
}

// appendAssign adds the assignment whose match is m, reading its right-hand
// side up to end. An `==` is a comparison, and an unterminated one is dropped.
func appendAssign(out []startupAssign, content string, m []int, end byte, dir string) []startupAssign {
	rest := content[m[1]:]
	if strings.HasPrefix(rest, "=") {
		return out
	}

	n := assignEnd(rest, end)
	if n < 0 {
		return out
	}

	rhs := strings.TrimSpace(rest[:n])
	if end == '>' {
		rhs = strings.TrimSpace(strings.TrimSuffix(rhs, "/"))
	}

	if rhs == "" {
		return out
	}

	return append(out, startupAssign{
		key: strings.ToLower(content[m[2]:m[3]]) + "." + strings.ToLower(content[m[4]:m[5]]),
		rhs: rhs,
		dir: dir,
	})
}

// assignEnd is the index of the first end byte in s outside a quoted string
// and outside parentheses, or -1. A quote is escaped by doubling it, which
// leaves the string closed and opened again, so it needs no case of its own.
func assignEnd(s string, end byte) int {
	var quote byte

	depth := 0

	for i := 0; i < len(s) && i < maxAssignLen; i++ {
		c := s[i]

		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			depth--
		case c == end && depth <= 0:
			return i
		}
	}

	return -1
}

// startupComponent is the component a shared-scope variable holds according
// to the startup templates of the application governing baseDir, or "" when
// they do not say. Several assignments that disagree name every component
// they give, pipe-separated, as a componentResolver may.
func (r *Resolver) startupComponent(variable, baseDir string, tr *callTrace) string {
	return r.startupComponentWithVisiting(variable, baseDir, tr, nil)
}

func (r *Resolver) startupComponentWithVisiting(variable, baseDir string, tr *callTrace, visiting map[string]bool) string {
	key, ok := splitSharedScope(variable)
	if !ok {
		return ""
	}

	if visiting == nil {
		visiting = map[string]bool{}
	}

	assigns := r.startupAssigns(baseDir)
	if len(assigns) == 0 {
		return ""
	}

	if r.indexer != nil && r.callerApplication != "" && !underAny([]string{r.callerApplication}, baseDir) {
		assigns = slices.Clone(assigns)
		for i := range assigns {
			assigns[i].anchor = true
		}
	}

	comp := r.typeOfShared(key, assigns, visiting)
	if comp != "" {
		tr.addf("resolved %q to %q from an assignment in a startup template (one the Application.cfc includes, or a configured startupFiles entry)", variable, comp)
	}

	return comp
}

// typeOfShared types key from every assignment of it in assigns.
func (r *Resolver) typeOfShared(key string, assigns []startupAssign, visiting map[string]bool) string {
	if visiting[key] || len(visiting) >= maxStartupTemplates {
		return ""
	}

	visiting[key] = true
	defer delete(visiting, key)

	var comps []string

	strict := false

	for i := range assigns {
		a := &assigns[i]
		if a.key == key && (a.bean != "" || a.strict || a.component != "") {
			strict = true

			break
		}
	}

	for i := range assigns {
		a := &assigns[i]
		if a.key != key {
			continue
		}

		c := r.typeOfExpr(a.rhs, a.dir, assigns, visiting)
		if a.component != "" {
			c = a.component
		}

		if a.bean != "" {
			c = r.startupLoopBean(a, assigns, visiting)
		}
		// A declaring-relative type must retain its source context when a page
		// outside that directory consumes the shared value.
		if a.anchor && c != "" && !strings.HasPrefix(c, "$") {
			if path := r.ComponentPath(c, a.dir); path != "" {
				c = path
			}
		}

		if strict && (c == "" || len(comps) > 0 && comps[0] != c) {
			return ""
		}

		if c != "" && !slices.Contains(comps, c) {
			comps = append(comps, c)
		}
	}

	return strings.Join(comps, "|")
}

// typeOfExpr types a startup assignment's right-hand side: a created
// component, another shared variable, or a chain of calls on either, walked
// through each hop's return type. Anything else is not typed.
//
// A call on a receiver (`REQUEST.kernel.getContextObject()`) is walked from
// the receiver before any resolver is tried on the call: a broad `get$1()`
// matches the tail of every getter, and acmeweb's REQUEST.context was typed
// as a `acme.contextobject` that does not exist, when servicehub says what
// getContextObject returns. The factory resolvers answer what the walk
// cannot, and a dynamicIfMissing one naming no file types nothing.
func (r *Resolver) typeOfExpr(rhs, dir string, assigns []startupAssign, visiting map[string]bool) string {
	rhs = joinedChain(rhs)
	root, methods := parser.FactoryCallChain(rhs)

	if root != "" && hasReceiver(root) {
		if comp := r.typeOfChain(rhs, dir, assigns, visiting); comp != "" {
			return comp
		}
	}

	if root != "" {
		if comp, ok := r.typeOfFactory(root, methods, dir, visiting); ok {
			return comp
		}
	}

	return r.typeOfChain(rhs, dir, assigns, visiting)
}

// hasReceiver reports whether a call is made on something: `a.b()` rather
// than `b()`. Only the text before the argument list counts.
func hasReceiver(call string) bool {
	head, _, _ := strings.Cut(call, "(")

	return strings.Contains(head, ".")
}

// typeOfFactory types a configured factory call and the methods chained on
// it. ok is false when no resolver claims the call.
func (r *Resolver) typeOfFactory(root string, methods []string, dir string, visiting map[string]bool) (string, bool) {
	comp, _, soft := r.matchResolver(root, nil, nil)
	if comp == "" {
		return "", false
	}

	if soft && !r.componentExists(comp, dir) {
		return "", true
	}

	for _, method := range methods {
		if strings.EqualFold(method, "init") {
			continue
		}

		def := r.ResolveFunc(comp, method, dir)
		if def == nil {
			return "", true
		}

		comp = r.returnComponentOfCached(def, visiting)
		if comp == "" || strings.HasPrefix(comp, "$") {
			return "", true
		}
	}

	return r.staticPath(comp), true
}

// typeOfChain types a created component, or a chain of calls on a shared
// variable or a resolver-matched receiver.
func (r *Resolver) typeOfChain(rhs, dir string, assigns []startupAssign, visiting map[string]bool) string {
	// A created component, alone or with init() on it. Anything else chained
	// on it is a call on the instance, whose return is not the instance:
	// `new Script().getLoose()` is no Script.
	for _, read := range []func(string) []string{createdComponent, newComponent} {
		if m := read(rhs); m != nil {
			return r.createdThenCalled(r.staticPath(m[1]), rhs, dir)
		}
	}

	if !isCallChain(rhs) {
		return ""
	}

	segs := strings.Split(stripCallArgs(rhs), ".")

	// The receiver is every segment before the first call; the hops, the calls.
	first := len(segs)

	for i, s := range segs {
		if strings.HasSuffix(s, "()") {
			first = i

			break
		}
	}

	if first == 0 {
		return ""
	}

	base := strings.Join(segs[:first], ".")

	comp := r.typeOfShared(strings.ToLower(base), assigns, visiting)

	if comp == "" {
		comp, _, _ = r.matchResolver(base, nil, nil)
	}

	for _, s := range segs[first:] {
		if comp == "" || comp == "$any" {
			return ""
		}

		hop := strings.TrimSuffix(s, "()")

		fd := r.ResolveFunc(comp, hop, dir)
		if fd == nil {
			return ""
		}

		comp, _, _ = r.chainHopReturnWithVisiting(comp, hop, "", fd, nil, visiting)
	}

	// A return type is recorded as written, runtime expressions and all:
	// servicehub's getContextObject() returns "#VARIABLES._core#context".
	if comp != "" && comp != "$any" {
		comp = r.staticPath(comp)
	}

	return comp
}

// joinedChain is s without the white space around the dots of a chain and
// before its argument lists: a chain broken over lines, `a.b⏎.c()`, is the one
// on a single line. What is quoted or in parentheses is kept.
func joinedChain(s string) string {
	if !strings.ContainsAny(s, " \t\r\n") {
		return s
	}

	var (
		b     strings.Builder
		quote byte
		depth int
		gap   int // where the white space not yet written starts, when before i
	)

	b.Grow(len(s))

	for i := range len(s) {
		c := s[i]

		if depth == 0 && quote == 0 {
			if lex.IsRegexpSpace(c) {
				continue
			}

			if gap < i && c != '.' && c != '(' && gap > 0 && s[gap-1] != '.' {
				b.WriteString(s[gap:i])
			}
		}

		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			depth--
		}

		b.WriteByte(c)

		gap = i + 1
	}

	return b.String()
}

// stripCallArgs empties every argument list in a chain, so it splits on dots:
// a.b(x.y).c() is a.b().c(). isCallChain has already checked the parentheses balance.
func stripCallArgs(s string) string {
	var b strings.Builder

	depth := 0

	for _, c := range s {
		switch {
		case c == '(':
			if depth == 0 {
				b.WriteRune(c)
			}

			depth++
		case c == ')':
			depth--
			if depth == 0 {
				b.WriteRune(c)
			}
		case depth == 0:
			b.WriteRune(c)
		}
	}

	return b.String()
}

// staticPath is a created component's path with the expression mappings
// applied, or "" when a runtime expression is left in it: "#x#.core.context"
// names nothing the resolver can find.
func (r *Resolver) staticPath(p string) string {
	for _, key := range r.expressionKeys() {
		for expr := range strings.SplitSeq(key, "|") {
			if expr != "" {
				p = strings.ReplaceAll(p, expr, r.ExpressionMappings[key])
			}
		}
	}

	if strings.Contains(p, "#") {
		return ""
	}

	return p
}

// isCallChain reports whether s is `a.b.c(args).d(args)`: identifiers joined
// by dots, each optionally followed by one balanced argument list. The list
// may hold anything, calls and named arguments included, because
// stripCallArgs empties it before the chain is split.
func isCallChain(s string) bool {
	i, hops := 0, 0

	for i < len(s) {
		j := i
		for j < len(s) && isIdentByte(s[j], j == i) {
			j++
		}

		if j == i {
			return false
		}

		hops++
		i = j

		if i < len(s) && s[i] == '(' {
			end := argsEnd(s, i)
			if end < 0 {
				return false
			}

			i = end
		}

		if i == len(s) {
			return hops > 1
		}

		if s[i] != '.' {
			return false
		}

		i++
	}

	return false
}

func isIdentByte(c byte, first bool) bool {
	return c == '_' || c == '$' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (!first && c >= '0' && c <= '9')
}

// argsEnd is the index just past the parenthesis closing the one at s[open],
// skipping quoted strings, or -1 when it never closes.
func argsEnd(s string, open int) int {
	var quote byte

	depth := 0

	for i := open; i < len(s); i++ {
		c := s[i]

		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}

	return -1
}

func (r *Resolver) startupLoopBean(a *startupAssign, assigns []startupAssign, visiting map[string]bool) string {
	comp := r.typeOfShared(a.factory, assigns, visiting)
	if comp == "" || strings.Contains(comp, "|") {
		return ""
	}

	getter := r.ResolveFunc(comp, "getBean", a.dir)

	declaration := r.ResolveFunc(comp, "declareBean", a.dir)
	if getter == nil || len(getter.Arguments) == 0 || !strings.EqualFold(getter.Arguments[0].Name, "beanName") || declaration == nil || len(declaration.Arguments) < 2 || !strings.EqualFold(declaration.Arguments[0].Name, "beanName") || !strings.EqualFold(declaration.Arguments[1].Name, "dottedPath") {
		return ""
	}

	return r.BeanLookup(a.bean)
}

// createdThenCalled is what rhs, which starts by creating comp, holds: comp
// itself, or what the calls chained on it return, each on what the one before
// does. init() returns the instance, by the convention every CFML constructor
// follows; `new mura.configBean().set( props )` is a configBean because set()
// returns this, and a call returning nothing typed leaves nothing.
func (r *Resolver) createdThenCalled(comp, rhs, dir string) string {
	tokens := significantTokens(rhs)

	open := indexKind(tokens, 0, parser.TokLParen)
	if open < 0 || comp == "" {
		return comp
	}

	end := producerGroupEnd(tokens, open, parser.TokLParen, parser.TokRParen)
	if end < 0 {
		return ""
	}

	lookup := r.FuncLookup(dir)

	for i := end + 1; i < len(tokens); {
		if i+2 >= len(tokens) || tokens[i].Kind != parser.TokDot || tokens[i+1].Kind != parser.TokIdent || tokens[i+2].Kind != parser.TokLParen {
			return ""
		}

		method := tokens[i+1].Value

		closing := producerGroupEnd(tokens, i+2, parser.TokLParen, parser.TokRParen)
		if closing < 0 {
			return ""
		}

		if !strings.EqualFold(method, "init") {
			comp = lookup(comp, method)
			if comp == "" || strings.HasPrefix(comp, "$") {
				return ""
			}

			comp = r.staticPath(comp)
		}

		i = closing + 1
	}

	return comp
}
