package resolve

import (
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
)

// A loop variable holds an element of the collection it iterates:
// `for ( var c in getComments() )` and `<cfloop array="#comments#" index="c">`
// give c an entity whenever the collection's element type is in the source. The
// parser files a loop variable as a declaration with no component, so a call on
// it read as one on an untyped variable.
//
// The collection's element type comes from what the source states:
//
//   - a persistent entity's one-to-many or many-to-many property, through its
//     generated getter (FunctionDef.ElementComponent), whether the loop calls the
//     getter or reads the property;
//   - a cborm service bound to an entity, whose getAll() returns an array of it,
//     unless it is asked for `properties`, when it returns structs;
//   - a local variable assigned from either, by its nearest preceding assignment
//     in the function, the rule a receiver's own ref follows.
//
// Anything else gives no element type and the variable stays untyped.

var maxElementHops = 4

// loopElement is the component call's receiver holds as the variable of a loop
// around the call, or "".
func (r *Resolver) loopElement(call *parser.CallSite, pr *parser.ParseResult, baseDir string, tr *callTrace) string {
	return r.loopElementD(call, pr, baseDir, tr, 0)
}

// loopElementD is loopElement reached depth hops into an element lookup. A
// collection read off a loop variable asks for that variable's loop again,
// and `<cfloop array="#x.getItems()#" item="x">` is its own loop: starting
// the lookup afresh there went round until the stack overflowed.
func (r *Resolver) loopElementD(call *parser.CallSite, pr *parser.ParseResult, baseDir string, tr *callTrace, depth int) string {
	name := strings.TrimPrefix(strings.ToLower(call.Variable), "local.")
	if name == "" || strings.ContainsAny(name, ".[") || pr == nil {
		return ""
	}

	start, end, caller := 0, -1, ""
	if scope, ok := enclosingScope(pr, call.Line); ok {
		start, end, caller = scope.Start, scope.End, scope.Name
	}

	loop, ok := enclosingLoop(r.loopsOf(pr)[name], name, int(call.Line), start, end)
	if !ok {
		return ""
	}

	if r.reboundInLoop(pr, name, loop, call) {
		return ""
	}

	collection := loop.collection

	// A script for-in over a struct binds its keys, which are strings: a
	// registry is a struct of the family, and its key is none of them.
	if loop.keys {
		if container, ok := registryExprName(collection); ok {
			if _, found := r.registryFamily(container, pr); found {
				tr.addf("%q is a key of the registry %q, a string", call.Variable, collection)

				return ""
			}
		}
	}

	comp := r.elementOf(collection, loop.header, start, caller, pr, baseDir, depth, "")
	if comp == "" {
		comp = r.binderMapping(pr, collection)
	}

	if comp != "" {
		tr.addf("%q is the variable of a loop over %q, whose elements are %q", call.Variable, collection, comp)
	}

	return comp
}

// reboundInLoop reports whether the loop's body has always given name another
// value by the time it gets to call: `for ( e in a ) { e = next(); e.go(); }`.
func (r *Resolver) reboundInLoop(pr *parser.ParseResult, name string, loop loopSpan, call *parser.CallSite) bool {
	use := int(call.StartByte)
	if !call.HasSpan {
		at, ok := lineOffset(pr.Content, int(call.Line))
		if !ok {
			return false
		}

		use = at
	}

	as := pr.Assignments()

	for _, i := range slices.Backward(assignmentsNaming(pr, name)) {
		a := &as[i]
		if a.Line < loop.header {
			break
		}

		if a.Operator == "=" && a.Value[1] <= use && assignsName(a, pr.Content, name) && r.lifeOf(pr, name, a.At, a.Value[1]).closes >= use {
			return true
		}
	}

	return false
}

// enclosingScope is the innermost function scope holding line.
func enclosingScope(pr *parser.ParseResult, line uint32) (parser.FuncScope, bool) {
	return pr.InnermostScopeAt(int(line))
}

type loopSpan struct {
	name, collection   string // the loop variable, lowercased without local., and what it iterates
	header, start, end int
	keys               bool // a script for-in, which binds a struct's keys and an array's elements
}

// enclosingLoop finds, among loops, the innermost one between lines start
// and end (end < 0 for the rest of the file) that binds name and holds line in
// its body.
func enclosingLoop(loops []loopSpan, name string, line, start, end int) (loopSpan, bool) {
	var best *loopSpan

	for i := range loops {
		s := &loops[i]
		if s.name != name || s.start > line || s.end < line || s.header < start || end >= 0 && s.header > end {
			continue
		}

		if best == nil || s.end-s.start < best.end-best.start {
			best = s
		}
	}

	if best == nil {
		return loopSpan{}, false
	}

	return *best, true
}

// loopsByName is a file's loops by the variable they bind.
type loopsByName map[string][]loopSpan

// loopsOf is every loop in pr's file by the variable it binds, found once per
// version of its content: the lookup runs for every untyped receiver, and
// finding them anew each time tokenised the whole file per call. Grouped,
// because walking every loop in the file per receiver was quadratic in a
// function of thousands of loops.
func (r *Resolver) loopsOf(pr *parser.ParseResult) loopsByName {
	o := r.owner()

	return o.loopCache.get(&o.mu, pr, func() []loopsByName {
		byName := loopsByName{}
		for _, s := range append(scriptLoops(o.fileTokens(pr)), tagLoops(pr.Content)...) {
			byName[s.name] = append(byName[s.name], s)
		}

		return []loopsByName{byName}
	})[0]
}

// fileSpans is what a per-file cache holds: the spans found in a file and the
// text they were found in.
//
// The caches were keyed by file and a hash of its text, so every edit of an
// open document added an entry and none replaced one, and each entry's spans
// were slices of the text it was found in: up to 4,096 versions of a document
// kept alive, ~2.8MB each for a 65,000-line component. Keyed by file, a new
// version replaces the last, and the text kept is the one the file's parse
// holds anyway. Comparing it costs nothing while it is the same string, where
// the hash read the whole file on every lookup.
type fileSpans[T any] struct {
	content string
	spans   []T
}

// spanCacheMaxBytes bounds the aggregate source text a single spanCache retains
// across files so read-only browsing or repeated scans without a save cannot
// pin hundreds of megabytes of file content.
const spanCacheMaxBytes = 16 << 20

// spanCache is a per-file cache of fileSpans, guarded by the resolver's mu.
type spanCache[T any] struct {
	files        map[string]fileSpans[T]
	held         int // spans held across files, for getWithin
	contentBytes int // aggregate len(content) across files
}

// get answers find for pr from the cache while pr's text is what it was last
// found in. mu guards c.
func (c *spanCache[T]) get(mu *sync.RWMutex, pr *parser.ParseResult, find func() []T) []T {
	return c.getWithin(mu, pr, find, 0)
}

// getWithin is get holding at most maxHeld spans across all files, when
// maxHeld is positive, as well as at most 4,096 files and spanCacheMaxBytes of
// source text: the token cache holds whole files' tokens. A file whose spans
// alone exceed maxHeld (or whose text alone exceeds spanCacheMaxBytes) is
// answered but not kept: kept, it would empty the cache for itself and be
// emptied out by the next file, re-reading every file each time.
func (c *spanCache[T]) getWithin(mu *sync.RWMutex, pr *parser.ParseResult, find func() []T, maxHeld int) []T {
	key := string(pr.URI)

	mu.RLock()

	e, ok := c.files[key]

	mu.RUnlock()

	if ok && e.content == pr.Content {
		return e.spans
	}

	spans := find()

	if (maxHeld > 0 && len(spans) > maxHeld) || len(pr.Content) > spanCacheMaxBytes {
		return spans
	}

	mu.Lock()
	if c.files == nil || len(c.files) >= 4096 || (maxHeld > 0 && c.held+len(spans) > maxHeld) || c.contentBytes+len(pr.Content) > spanCacheMaxBytes {
		c.files = make(map[string]fileSpans[T])
		c.held = 0
		c.contentBytes = 0
	}

	prev := c.files[key]
	c.held += len(spans) - len(prev.spans)
	c.contentBytes += len(pr.Content) - len(prev.content)
	c.files[key] = fileSpans[T]{content: pr.Content, spans: spans}
	mu.Unlock()

	return spans
}

// loopBodyEnd is the index of the token ending the body that starts at at, the
// one after a loop's header: the closing brace of a block, or, for a loop
// written without braces, the end of its one statement. -1 when it has none.
func loopBodyEnd(tokens []parser.Token, at int) int {
	if at >= len(tokens) {
		return -1
	}

	if tokens[at].Kind == parser.TokLBrace {
		return producerGroupEnd(tokens, at, parser.TokLBrace, parser.TokRBrace)
	}

	for i := at; i < len(tokens); i++ {
		end := i

		if i > at && startsStatement(tokens, i) {
			return i - 1
		}

		switch tokens[i].Kind {
		case parser.TokSemicolon:
			return i
		case parser.TokRBrace:
			return i - 1
		case parser.TokLParen:
			end = producerGroupEnd(tokens, i, parser.TokLParen, parser.TokRParen)
		case parser.TokLBrace:
			end = producerGroupEnd(tokens, i, parser.TokLBrace, parser.TokRBrace)

			// The block of an if, else, or a loop ends the statement, unless an
			// else goes on with it; a struct's does not.
			if end >= 0 && i > at && (tokens[i-1].Kind == parser.TokRParen || isWord(tokens[i-1], "else")) &&
				(end+1 >= len(tokens) || !strings.EqualFold(tokens[end+1].Value, "else")) {
				return end
			}
		default:
		}

		if end < 0 {
			return -1
		}

		i = end
	}

	return len(tokens) - 1
}

// scriptLoops are the `for ( [var] name in collection ) { … }` loops in
// content, with braces or without.
func scriptLoops(tokens []parser.Token) []loopSpan {
	var out []loopSpan

	for i := 0; i+4 < len(tokens); i++ {
		if !strings.EqualFold(tokens[i].Value, "for") || tokens[i+1].Kind != parser.TokLParen {
			continue
		}

		j := i + 2
		if strings.EqualFold(tokens[j].Value, "var") {
			j++
		}

		if j+1 >= len(tokens) || tokens[j].Kind != parser.TokIdent || !strings.EqualFold(tokens[j+1].Value, "in") {
			continue
		}

		closeParen := producerGroupEnd(tokens, i+1, parser.TokLParen, parser.TokRParen)
		if closeParen < 0 {
			continue
		}

		bodyEnd := loopBodyEnd(tokens, closeParen+1)
		if bodyEnd <= closeParen {
			continue
		}

		out = append(out, loopSpan{
			name:       strings.TrimPrefix(strings.ToLower(tokens[j].Value), "local."),
			collection: producerText(tokens[j+2 : closeParen]),
			header:     int(tokens[i].Line),
			start:      int(tokens[closeParen+1].Line),
			end:        int(tokens[bodyEnd].Line),
			keys:       true,
		})
	}

	return out
}

// tagLoops are the `<cfloop array="#collection#" index|item="name">` loops in
// content, each to its matching </cfloop>.
func tagLoops(content string) []loopSpan {
	type open struct {
		span  loopSpan
		match bool
	}

	var (
		out   []loopSpan
		stack []open
	)

	lines := parser.NewLineTable(content)

	tags := parser.CFTags(content, "cfloop")
	for i := range tags {
		line := lines.LineOf(tags[i].Start)

		if tags[i].Close {
			if len(stack) == 0 {
				continue
			}

			top := stack[len(stack)-1]
			stack = stack[:len(stack)-1]

			if top.match {
				top.span.end = line
				out = append(out, top.span)
			}

			continue
		}

		attrs := tags[i].Attrs()

		variable := attrs["index"]
		if collection := attrs["collection"]; collection != "" {
			// A collection loop's item is the value it holds, and its index
			// the key — a string, which types no component. Without an item
			// the loop's variable stays unkeyed.
			variable = attrs["item"]

			stack = append(stack, open{span: loopSpan{
				name:       strings.TrimPrefix(strings.ToLower(variable), "local."),
				collection: strings.Trim(collection, "#"), header: line, start: line,
			}, match: strings.ContainsAny(collection, "#") || attrs["item"] != ""})

			continue
		}

		if variable == "" {
			variable = attrs["item"]
		}

		if attrs["item"] != "" {
			// A loop that names an item holds the element there: an array
			// loop's index, when an item is named too, is the element's
			// position, not the element.
			variable = attrs["item"]
		}

		array := strings.TrimSpace(attrs["array"])
		match := array != "" && variable != "" &&
			strings.HasPrefix(array, "#") && strings.HasSuffix(array, "#") && strings.Count(array, "#") == 2

		stack = append(stack, open{span: loopSpan{
			name:       strings.TrimPrefix(strings.ToLower(variable), "local."),
			collection: strings.Trim(array, "#"), header: line, start: line,
		}, match: match})
	}

	return out
}

// allTokens is the tokens of content with comments skipped. The slice is shared:
// the same text is asked for again and again (a scan of ContentBox tokenized 16MB
// of text for 4.3MB of distinct text, a function body once per expression read
// from it), so the answer is kept and handed out, and a caller that edits what
// it is given copies first (significantTokens and invokeArgument do). Its
// capacity is its length, so an append copies too.
func allTokens(content string) []parser.Token {
	if len(content) < minMemoTokenText {
		return tokenize(content)
	}

	tokenMemo.mu.Lock()
	tokens, ok := tokenMemo.lookup(content)
	tokenMemo.mu.Unlock()

	if ok {
		return tokens
	}

	tokens = tokenize(content)

	tokenMemo.mu.Lock()
	tokenMemo.store(content, tokens)
	tokenMemo.mu.Unlock()

	return tokens
}

const (
	// minMemoTokenText is the shortest text worth remembering: a short window
	// tokenizes faster than the map hashes it.
	minMemoTokenText = 64
	// maxMemoTokens bounds each of the memo's two generations, so the memo
	// holds at most about 8 MB of tokens. Whole files are tokenized by their
	// own caches (fileTokens) or walked once (withoutComments), so what passes
	// through here is function bodies and expression windows.
	maxMemoTokens = 1 << 17
)

// tokenMemo is allTokens' memory, keyed by the text. A key shares the bytes of
// the file it was cut from, so holding one holds that file's text until the
// memo lets it go.
//
// It keeps two generations. When the current one fills it becomes the
// previous, and the previous is dropped; a text found in the previous moves
// back to the current. The memo used to drop everything when full, and under
// a scan's parallel workers that came about once a workspace pass: what was
// being worked on was lost with the rest, and the share of tokens it saved
// swung by a third between two runs of the same scan.
var tokenMemo = tokenGenerations{current: map[string][]parser.Token{}}

type tokenGenerations struct {
	mu                sync.Mutex
	current, previous map[string][]parser.Token
	held              int // tokens in current
}

// lookup is content's tokens, if held. Callers hold mu.
func (g *tokenGenerations) lookup(content string) ([]parser.Token, bool) {
	if tokens, ok := g.current[content]; ok {
		return tokens, true
	}

	tokens, ok := g.previous[content]
	if ok {
		delete(g.previous, content)
		g.put(content, tokens)
	}

	return tokens, ok
}

// store keeps content's tokens. Callers hold mu.
func (g *tokenGenerations) store(content string, tokens []parser.Token) {
	if _, dup := g.current[content]; !dup {
		g.put(content, tokens)
	}
}

func (g *tokenGenerations) put(content string, tokens []parser.Token) {
	if g.held+len(tokens) > maxMemoTokens {
		g.previous, g.current, g.held = g.current, map[string][]parser.Token{}, 0
	}

	g.current[content] = tokens
	g.held += len(tokens)
}

// maxScratchTokens is the longest buffer tokenizeScratch keeps, 2 MB of tokens.
const maxScratchTokens = 1 << 16

// tokenizeScratch holds the buffers tokenize reads into. How many tokens a
// text has is known only once it is read: a buffer sized by guessing was mostly
// spare on a file of markup or comments, and was kept or copied again.
var tokenizeScratch sync.Pool

// tokenize is content's tokens, comments skipped, in a slice of just their
// number.
func tokenize(content string) []parser.Token {
	buf, ok := tokenizeScratch.Get().(*[]parser.Token)
	if !ok {
		buf = new([]parser.Token)
	}

	scratch := (*buf)[:0]

	sc := parser.NewSourceScanner(content)
	for tok := sc.NextSkipComments(); tok.Kind != parser.TokEOF; tok = sc.NextSkipComments() {
		scratch = append(scratch, tok)
	}

	tokens := make([]parser.Token, len(scratch))
	copy(tokens, scratch)

	if cap(scratch) <= maxScratchTokens {
		// A token left in the buffer would keep its text alive.
		clear(scratch)

		*buf = scratch
		tokenizeScratch.Put(buf)
	}

	return tokens
}

// elementOf is the component each element of the collection expression holds,
// as written on line header of the function between start and header, or "".
func (r *Resolver) elementOf(expression string, header, start int, caller string, pr *parser.ParseResult, baseDir string, depth int, leaf string) string {
	return r.elementOfAt(expression, header, start, 0, caller, pr, baseDir, depth, leaf)
}

func (r *Resolver) elementOfAt(expression string, header, start, beforeByte int, caller string, pr *parser.ParseResult, baseDir string, depth int, leaf string) string {
	expression = strings.TrimSpace(producerText(producerTokens(expression)))
	expression = strings.ReplaceAll(strings.ReplaceAll(expression, " . ", "."), " (", "(")

	if depth > maxElementHops || expression == "" {
		return ""
	}

	// An inline array literal: `[ new Other(), new Other() ]`.
	if strings.HasPrefix(expression, "[") && strings.HasSuffix(expression, "]") {
		if comp := r.arrayLiteralElement(expression, header, caller, pr, baseDir, depth); comp != "" {
			return comp
		}
	}

	// A registry's own element read: a struct a ComponentListPackageAsStruct
	// recipe fills, whose values are the package's family components.
	if name, ok := registryExprName(expression); ok {
		if fact, found := r.registryFamily(name, pr); found {
			return familyComp(fact)
		}
	}

	self := fileuri.Path(pr.URI)

	if receiver, calls, ok := collectionCallChain(expression); ok {
		return r.chainElementAt(receiver, calls, header, start, beforeByte, caller, pr, baseDir, depth, leaf)
	}

	// A view's prc.X is what the handler action rendering the view assigns,
	// and its args.X what the renders of it pass.
	if name, ok := prcMember(expression); ok {
		return r.viewPrcElement(name, pr, depth)
	}

	if scope, rest, ok := strings.Cut(expression, "."); ok && strings.EqualFold(scope, "rc") && rest != "" {
		return r.fw1ViewRcElement(rest, pr, depth)
	}

	if scope, name, ok := strings.Cut(expression, "."); ok && strings.EqualFold(scope, "args") {
		return r.viewArgsElement(name, pr, depth)
	}

	// A field of the struct a local's call returned: results.comments.
	if f := structField(expression); f != nil && !isScopeWord(f[1]) {
		if rhs, _, _, _, ok := r.localAssignmentBefore(pr, f[1], start, header, beforeByte); ok {
			return r.fieldElement(rhs, f[2], header, caller, pr, baseDir, leaf)
		}

		return ""
	}

	// The same through a key the subclass spells: results[ variables.entityPlural ],
	// where each subclass sets entityPlural to the name its service's struct uses.
	if f := keyedField(expression); f != nil && !isScopeWord(f[1]) && leaf != "" {
		key := r.leafLiteral(leaf, fileuri.Path(pr.URI), f[2])
		if key == "" {
			return ""
		}

		if rhs, _, _, _, ok := r.localAssignmentBefore(pr, f[1], start, header, beforeByte); ok {
			return r.fieldElement(rhs, key, header, caller, pr, baseDir, leaf)
		}

		return ""
	}

	m := loopPath(expression)
	if m == nil {
		// An element read under a key — fields[idx], a struct-key element
		// of a local — is the element of the collection the read indexes:
		// the read's own brackets name no chain and no member. Only what
		// the collection proves answers; a dynamic guess is no answer.
		if k := indexedRead(expression); k != nil && !isScopeWord(k[1]) {
			comp := r.elementOfAt(k[1], header, start, beforeByte, caller, pr, baseDir, depth+1, leaf)
			if comp != "" && (!strings.HasPrefix(comp, "$") || strings.HasPrefix(comp, familyPrefix)) {
				return comp
			}

			if comp := r.localStructMapElement(k[1], caller, pr, baseDir, depth); comp != "" {
				return comp
			}

			// A native handle's struct-notation element, as its contract
			// states it: a MongoDB database handle's db["coll"].
			return r.nativeElementOf(k[1], conv.Uint32(header), caller, pr, baseDir, lookupCtx{depth: depth, leaf: leaf})
		}

		return ""
	}

	scope, name := strings.ToLower(m[1]), m[2]

	if scope == "" || scope == "local" {
		if elem, ok := r.localElementOf(name, self, header, start, beforeByte, caller, pr, baseDir, depth, leaf); ok {
			return elem
		}

		if scope == "local" {
			return ""
		}
	}

	// A loop over an argument: what the argument holds is the collection,
	// not an element of it, so its component says nothing about the loop
	// variable. Typing the variable as the argument checked each element's
	// calls against the collection's own component. A dynamic collection's
	// elements are dynamic, though.
	if scope == "arguments" {
		if comp, _ := r.receiverComponentD(expression, conv.Uint32(header), caller, "", pr, baseDir, nil, lookupCtx{depth: depth + 1, leaf: leaf}); comp == "$any" {
			return comp
		}

		return ""
	}

	// The component's own property, read through the variable it fills.
	return r.methodElement(self, "get"+name, "", baseDir, depth)
}

func (r *Resolver) localElementOf(name, self string, header, start, beforeByte int, caller string, pr *parser.ParseResult, baseDir string, depth int, leaf string) (string, bool) {
	rhs, assignedLine, assignedAt, assignedEnd, ok := r.localAssignmentBefore(pr, name, start, header, beforeByte)

	// A callback's parameter is not the variable of that name outside it.
	if beforeByte > 0 {
		for closure := range r.closuresHolding(pr, beforeByte) {
			if lex.ContainsFold(closure.params, name) && (!ok || assignedAt < closure.from) {
				return "", true
			}
		}
	}

	if !ok {
		return "", false
	}

	// A registry read under a name no recipe spells: the container's
	// name a list-loop item's concatenation makes, whose turns each
	// name one of the template's own containers.
	if comp := r.indirectRegistryPickup(rhs, header, pr); comp != "" {
		return comp, true
	}

	// A member's own getter that copies its own fields —
	// `var fields=duplicate(variables.fields)` in an overridden
	// getCustomFields — walks the member's own literal of it, and
	// the loop over the copy reads as the getter's element proves.
	if comp := r.memberCopyElement(pr, rhs, name, header, self); comp != "" {
		return comp, true
	}

	// With no byte to go by, the use may be anywhere on its line.
	use := byteSpan{beforeByte, beforeByte}
	if beforeByte <= 0 {
		use = lineSpan(pr.Content, header)
	}

	if comp := r.appendedElement(name, rhs, header, caller, pr, baseDir, depth); comp != "" {
		return comp, true
	}

	if builtHere(rhs) && !r.heldUntil(pr, name, assignedAt, assignedEnd, use) {
		return "", true
	}

	return r.elementOfAt(rhs, assignedLine, start, assignedAt, caller, pr, baseDir, depth+1, leaf), true
}

// memberCopyElement is the element the member's own getter proves for a
// variable it duplicates out of the member's own fields: `var
// fields=duplicate(variables.fields)` in an overridden getCustomFields,
// whose loop the page reads through. Only a copy of the same name reads.
func (r *Resolver) memberCopyElement(pr *parser.ParseResult, rhs, name string, header int, self string) string {
	src, dup := duplicatePlain(rhs)
	if !dup {
		return ""
	}

	if lex.HasPrefixFold(src, "variables.") {
		src = src[len("variables."):]
	}

	if !strings.EqualFold(src, name) {
		return ""
	}

	fn, ok := enclosingScope(pr, conv.Uint32(header))
	if !ok {
		return ""
	}

	set, _ := r.memberArrayElements(self, fn.Name)

	return set
}

// methodElement is the element type of what method returns on comp.
func (r *Resolver) methodElement(comp, method, arguments, baseDir string, depth int) string {
	// A registry family's getter: the element its files' array literals
	// prove, or untyped. A multi-family receiver's element is the union of
	// its families' elements — the receiver holds exactly one family — and
	// it is an answer only when every family proves one.
	if refs := familyRefs(comp); len(refs) > 0 {
		var elements []string

		for _, ref := range refs {
			set := r.familyLoopElement(ref.members, method)
			if set == "" {
				return ""
			}

			for alt := range strings.SplitSeq(set, "|") {
				if !slices.Contains(elements, alt) {
					elements = append(elements, alt)
				}
			}
		}

		slices.Sort(elements)

		return strings.Join(elements, "|")
	}

	if comp == "" || strings.HasPrefix(comp, "$") {
		return ""
	}

	fd := r.ResolveFunc(comp, method, baseDir)
	if fd == nil {
		return ""
	}

	if fd.ElementComponent != "" {
		return r.withSubclasses(r.ComponentPath(fd.ElementComponent, filepath.Dir(fileuri.Path(fd.URI))))
	}

	if fd.CollectionValues != nil {
		return "$builtin.native.string"
	}

	// cborm: a service bound to an entity returns an array of it from getAll(),
	// and structs when asked for some of its properties; and from a finder of
	// its own built on a criteria list() (returnsCriteriaList).
	if returnsEntityArray(method, arguments) || r.returnsCriteriaList(fd) {
		if entity := r.boundEntity(r.ComponentPath(comp, baseDir)); entity != "" {
			return r.withSubclasses(r.ComponentPath(entity, baseDir))
		}
	}

	// The collection the function's own body builds: an array the body
	// starts empty, appends to, and returns — the appended values' common
	// component is the element.
	if elem := r.builtCollectionElement(fd); elem != "" {
		return elem
	}

	// The collection the function's field holds: the function returns the
	// field, and the file's own assignments fill it — a local assigned an
	// empty array, appended with values, assigned to the field.
	if elem := r.builtFieldElement(fd); elem != "" {
		return elem
	}

	if elem := r.builtStructMapElement(fd, depth); elem != "" {
		return elem
	}

	return ""
}

// withSubclasses is the entity at path and every component in the workspace
// that extends it, directly or not, as alternatives: an ORM collection of an
// entity holds its subclasses too. ContentBox's subscriber holds
// BaseSubscription entities and calls getRelatedContent() on the comment ones,
// a CommentSubscription method, under `case "Comment"`. A method any of them
// declares is found.
func (r *Resolver) withSubclasses(path string) string {
	if path == "" || r.Index == nil {
		return path
	}

	all := []string{path}

	for i := 0; i < len(all) && len(all) < 16; i++ {
		base := all[i]
		name := strings.TrimSuffix(filepath.Base(base), filepath.Ext(base))

		for _, u := range r.Index.FilesExtendingName(name) {
			sub := cfpath.FromURI(u)

			if slices.ContainsFunc(all, func(p string) bool { return cfpath.SamePath(p, sub) }) {
				continue
			}

			if r.descendsFrom(sub, base) {
				all = append(all, sub)
			}
		}
	}

	// The entity itself last: a missing method's reason names the last
	// alternative, and the collection is declared as the entity.
	return strings.Join(append(all[1:], all[0]), "|")
}

// sourceText is strings.Join(strings.Split(content, "\n")[from:to], "\n"),
// clipped to the lines content has: the text of those lines, as a substring
// of content rather than a copy. "" when the window holds no line.
func sourceText(content string, from, to int) string {
	from = max(from, 0)

	begin, ok := lineOffset(content, from)
	if !ok || to <= from {
		return ""
	}

	end, ok := lineOffset(content, to)
	if !ok {
		return content[begin:]
	}

	return content[begin : end-1]
}

func isScopeWord(s string) bool {
	switch strings.ToLower(s) {
	case "local", "variables", "this", "arguments", "prc", "rc", "session", "application", "request":
		return true
	default:
		return false
	}
}

// returnsEntityArray reports whether a cborm service call hands back an array
// of its entity: getAll() unless it asks for properties, findAllWhere(), and
// list() once it is told asQuery = false (it answers a query otherwise).
func returnsEntityArray(method, arguments string) bool {
	lower := strings.ToLower(arguments)

	switch strings.ToLower(method) {
	case "getall":
		return !strings.Contains(lower, "properties")
	case "findallwhere":
		return true
	case "list":
		return asQueryFalseIn(lower) && !strings.Contains(lower, "properties")
	}

	return false
}
