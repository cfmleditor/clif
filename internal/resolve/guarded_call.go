package resolve

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

// A call the code checks for before making it is not a missing method:
//
//	if ( structKeyExists( variables.config, "onShutdown" ) ) {
//		variables.config.onShutdown( this );
//	}
//
// is LogBox calling a convention its config may or may not follow. The guard
// is structKeyExists( receiver, "method" ), receiver.keyExists( "method" ) or
// isDefined( "receiver.method" ), not negated, in the function making the
// call, and the call must sit in what the guard controls: the block of the if
// it opens (a brace group, or a <cfif> up to its close), or the rest of the
// statement when there is no block.

// The guards are the parse's calls (guardCalls): a check in a comment, in
// markup or in a string that is no expression is none, and where a call
// starts and ends is where the parse read it.

// existsGuardNames, instanceGuardNames and nullGuardNames are the calls the
// guards are written with; the plain parse records them (readerCallNames).
var (
	existsGuardNames   = []string{"structKeyExists", "keyExists", "isDefined"}
	instanceGuardNames = []string{"isInstanceOf", "checkForInstanceOf"}
	nullGuardNames     = []string{"isNull", "structKeyExists"}
)

// guardCalls are the calls of names pr's file makes that start at or after
// from and end by to, in the order they are written: pr's own record when
// it holds these names' calls, else the file's plain parse's.
func (r *Resolver) guardCalls(pr *parser.ParseResult, from, to int, names ...string) []parsedCall {
	return parsedCallsAt(pr.Content, r.recordingCallsOf(pr, names).CallsWrittenWithin(from, to, names...))
}

// recordingCallsOf is pr when it holds the calls of names, else a parse of its
// text that does.
func (r *Resolver) recordingCallsOf(pr *parser.ParseResult, names []string) *parser.ParseResult {
	switch {
	case pr.RecordsCallsOf(names...):
		return pr
	case pr.URI.IsFile():
		return r.plainParseOf(fileuri.Path(pr.URI), pr.Content)
	default:
		return parser.ParseWithOptions(pr.URI, pr.Content, &parser.ParseOptions{FindCalls: readerCallNames})
	}
}

// existsChecks are the calls guardCalls gives for existsGuardNames that may
// check for a member called funcName. The file's checks are sorted by the
// member they name once per parse: reading every one of them for each call was
// quadratic, and slow, in a file of guarded calls.
func (r *Resolver) existsChecks(pr *parser.ParseResult, funcName string, from, to int) []parsedCall {
	byMember, _ := pr.Memo("existsChecks", func() any {
		checks := map[string][]parser.CallSite{}

		sites := r.recordingCallsOf(pr, existsGuardNames).CallsWritten(existsGuardNames...)
		for i := range sites {
			call, ok := spanCall(pr.Content, &sites[i])
			if !ok {
				continue
			}

			pieces := call.pieces()
			if len(pieces) == 0 {
				continue
			}

			if text, ok := soleString(pieces[len(pieces)-1]); ok {
				member := lastSegment(text)
				checks[member] = append(checks[member], sites[i])
			}
		}

		return checks
	}).(map[string][]parser.CallSite)

	var within []parser.CallSite

	named := byMember[lastSegment(funcName)]
	for i := range named {
		if int(named[i].StartByte) >= from && int(named[i].EndByte) <= to {
			within = append(within, named[i])
		}
	}

	return parsedCallsAt(pr.Content, within)
}

// lastSegment is what follows the last dot of a dotted name, lowercased.
func lastSegment(name string) string {
	return strings.ToLower(name[strings.LastIndexByte(name, '.')+1:])
}

// existsCheckGuarding describes the check that guards the call to funcName on
// variable at line (0-based), for the explain trace, or is "" when none does:
// one whose block holds the call, or a negated one whose if leaves the
// function before the call (exitGuard).
func (r *Resolver) existsCheckGuarding(pr *parser.ParseResult, variable, funcName string, line int) string {
	if funcName == "" {
		return ""
	}

	text, start, ok := guardText(pr, variable, funcName, line)
	if !ok {
		return ""
	}

	for _, m := range existsGuards(pr.Content, r.existsChecks(pr, funcName, start, start+len(text)), variable, funcName) {
		from, to := m[0]-start, m[1]-start
		at := line - strings.Count(text[from:], "\n") + 1

		switch {
		case guards(text, from, to):
			return fmt.Sprintf("inside the block of `%s` (line %d)", text[from:to], at)
		case exitGuard(text, from, to):
			return fmt.Sprintf("after `%s` (line %d), whose branch leaves the function when the check fails", text[from:to], at)
		}
	}

	return ""
}

// guardReceiver is the receiver a guard must name for call: its variable, or
// for a call chained on hops the chain as written up to the method, with its
// spaces taken out (`arguments.context.getUser()`), as spells reads a guard's
// argument. A guard on the variable alone checks a different object, and
// `structKeyExists( arguments.context.getUser(), "x" )` named nothing the
// call's variable spells. It is "" when the written chain cannot be read,
// which no guard names.
func guardReceiver(pr *parser.ParseResult, call *parser.CallSite) string {
	if len(call.Chain) == 0 {
		return call.Variable
	}

	if pr == nil || !call.HasSpan || int(call.StartByte) > len(pr.Content) {
		return ""
	}

	before := strings.TrimRight(pr.Content[:call.StartByte], " \t\r\n")
	if !strings.HasSuffix(before, ".") {
		return ""
	}

	before = strings.TrimRight(before[:len(before)-1], " \t\r\n")
	written := strings.Join(strings.Fields(before[chainStart(before):]), "")

	if !lex.HasPrefixFold(written, call.Variable) {
		return ""
	}

	return written
}

// chainStart is where the chain of names, dots and argument lists ending s
// begins: `x = a.b( 1 ).c()` gives the offset of a.
func chainStart(s string) int {
	i := len(s)

	for i > 0 {
		c := s[i-1]

		switch {
		case c == ')' || c == ']':
			open := matchingOpen(s, i-1)
			if open < 0 {
				return i
			}

			i = open
		case c == '.' || c == '$' || lex.IsIdent(c):
			i--
		default:
			return i
		}
	}

	return i
}

// matchingOpen is the offset of the bracket that closes at s[end], or -1.
func matchingOpen(s string, end int) int {
	closer := s[end]
	opener := byte('(')

	if closer == ']' {
		opener = '['
	}

	depth := 0

	for i := end; i >= 0; i-- {
		switch s[i] {
		case closer:
			depth++
		case opener:
			depth--
			if depth == 0 {
				return i
			}
		}
	}

	return -1
}

// guardText is the code of the function holding line, from its start to the
// call to variable.funcName on that line, and the offset it starts at.
func guardText(pr *parser.ParseResult, variable, funcName string, line int) (string, int, bool) {
	if pr == nil || variable == "" {
		return "", 0, false
	}

	from := 0
	if scope := pr.FuncScopeAt(line); scope.Start != -1 {
		from = scope.Start
	}

	start, ok := lineOffset(pr.Content, from)
	if !ok {
		return "", 0, false
	}

	at, ok := lineOffset(pr.Content, line)
	if !ok {
		return "", 0, false
	}

	if i := parser.IndexFold(lineOfContent(pr.Content, line), variable+"."+funcName); i >= 0 {
		at += i
	}

	return pr.Content[start:at], start, true
}

// guards reports whether the check at text[from:to] guards the end of text:
// not negated, and what it opens still open there. A qualifier on the
// check's function (variables.utility.checkForInstanceOf) is stepped over.
func guards(text string, from, to int) bool {
	head := strings.TrimRight(text[:from], "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_$.")
	if !strings.HasSuffix(text[:from], ".") {
		head = text[:from]
	}

	return !negatedGuard(head) && controls(head, text[to:])
}

// negatedGuard reports whether the text before a guard ends in a negation.
func negatedGuard(before string) bool {
	before = strings.TrimRight(before, " \t")
	if strings.HasSuffix(before, "!") {
		return true
	}

	l := strings.ToLower(before)

	return strings.HasSuffix(l, " not") || strings.HasSuffix(l, "(not")
}

// afterOpeningTagEnd returns the slice of after past the closing '>' of the
// opening <cfif ...> tag (ignoring '>' inside quoted strings), or false if
// after ends before that '>' (the call is inside the <cfif> condition itself).
func afterOpeningTagEnd(after string) (string, bool) {
	var quote byte

	for i := 0; i < len(after); i++ {
		c := after[i]
		if quote != 0 {
			if c == quote {
				if i+1 < len(after) && after[i+1] == quote {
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

		if c == '>' {
			return after[i+1:], true
		}
	}

	return "", false
}

// controls reports whether the code the guard opens is still open at the end
// of after, the text from the guard to the call.
func controls(before, after string) bool {
	if isTagGuard(before) {
		body, closed := afterOpeningTagEnd(after)
		if !closed {
			// The call is still inside the <cfif ...> condition itself (e.g. `<cfif isObject(x) and x.foo()>`).
			return true
		}

		depth := 1

		for _, tag := range parser.CFTags(body, "cfif", "cfelse", "cfelseif") {
			switch tag.Name {
			case "cfif":
				if tag.Close {
					depth--
					if depth == 0 {
						return false
					}
				} else {
					depth++
				}
			case "cfelse", "cfelseif":
				if !tag.Close && depth == 1 {
					return false
				}
			}
		}

		return depth > 0
	}

	// The braces and semicolons are the script scanner's: one in a string or
	// a comment between the guard and the call ends nothing. A byte count
	// took `log( "done; }" )` inside the guarded block for its end.
	depth, opened := 0, false
	scanner := parser.NewScriptScanner(after)

	for {
		switch tok := scanner.NextSkipComments(); tok.Kind {
		case parser.TokEOF:
			return opened && depth > 0 || !opened && strings.Count(after, "\n") <= 1
		case parser.TokLBrace:
			depth++
			opened = true
		case parser.TokRBrace:
			depth--
			if depth <= 0 {
				return false
			}
		case parser.TokSemicolon:
			if !opened {
				return false
			}
		default:
		}
	}
}

// isTagGuard reports whether the guard is in a <cfif> or <cfelseif>.
func isTagGuard(before string) bool {
	l := strings.ToLower(before)
	tag, script := strings.LastIndex(l, "<cf"), strings.LastIndexAny(l, ">;{}")

	return tag >= 0 && tag > script
}

func lineOffset(content string, n int) (int, bool) {
	return lineStarts.of(content, parser.NewLineTable).Start(n)
}

// lineStarts remembers the line table of the texts lineOffset was asked about
// most recently. lineOffset counted newlines from the top on every call, and
// it is asked once or more per call site a file holds, so a file was walked
// again for each: 0.7s of acmeweb's code map. A text is recognised by its
// bytes, which for the same file's content is a pointer comparison.
var lineStarts = &textCache[parser.LineTable]{size: func(s parser.LineTable) int { return 4 * len(s) }}

const (
	textCacheSlots = 64
	// textCacheBytes bounds the texts a textCache keeps alive, and what it
	// derived from them: in the editor's long-lived process each is a version
	// of a document, and 64 versions of a large component were hundreds of
	// megabytes held for nothing. It is sized for a batch scan, whose workers
	// each ask about a file of their own at once: a budget the files in flight
	// outgrow evicts one worker's file for another's, and every call then
	// rebuilds its file's table.
	textCacheBytes = 128 << 20
)

// LimitTextCaches bounds each of the process's text caches to bytes, for a
// long-lived process (the editor's, the MCP server's) whose entries are mostly
// superseded versions of a document; a batch scan keeps the default, sized
// for its workers. It applies to what is cached from then on, except while a
// batch runs (BatchTextCaches), and returns a function putting back the
// budgets it replaced.
func LimitTextCaches(bytes int) (restore func()) {
	prevLines, prevDecls, prevCode := lineStarts.setBudget(bytes), declaredNames.setBudget(bytes), codeMemo.setBudget(bytes)
	prevIncludes, prevBraces := includePaths.setBudget(bytes), braces.setBudget(bytes)
	prevAssigned := [2]int{assignmentMemo[0].setBudget(bytes), assignmentMemo[1].setBudget(bytes)}
	prevTokens := longLivedTokenBytes.Swap(int64(bytes))

	// The parser's shared token lists are bounded with the rest, unless a
	// batch is running and has them at its own budget.
	if batchesRunning.Load() == 0 {
		parser.SetSharedTokenLimit(bytes)
	}

	return func() {
		lineStarts.setBudget(prevLines)
		declaredNames.setBudget(prevDecls)
		codeMemo.setBudget(prevCode)
		includePaths.setBudget(prevIncludes)
		braces.setBudget(prevBraces)
		assignmentMemo[0].setBudget(prevAssigned[0])
		assignmentMemo[1].setBudget(prevAssigned[1])
		longLivedTokenBytes.Store(prevTokens)

		if batchesRunning.Load() == 0 {
			parser.SetSharedTokenLimit(tokenLimitNow())
		}
	}
}

// ForgetText drops what the process's text caches hold for text, a version of
// an open document an edit has just replaced. Nothing asks about it again, and
// it would otherwise stay until as many later versions had pushed it out.
func ForgetText(text string) {
	lineStarts.forget(text)
	declaredNames.forget(text)
	codeMemo.forget(text)
	includePaths.forget(text)
	braces.forget(text)

	for _, c := range assignmentMemo {
		c.forget(text)
	}

	parser.ForgetSharedTokens(text)
}

// longLivedTokenBytes is the bound LimitTextCaches set on the parser's shared
// token lists, or zero when none is set.
var longLivedTokenBytes atomic.Int64

// tokenLimitNow is the bound the shared token lists are held to outside a batch.
func tokenLimitNow() int {
	if n := int(longLivedTokenBytes.Load()); n > 0 {
		return n
	}

	return parser.DefaultSharedTokenBytes
}

// BatchTextCaches lifts LimitTextCaches' budget to the batch default until
// the returned function is called. A scan or map run inside a long-lived
// process has a worker per core asking about a file of its own at once, and
// the long-lived budget would evict one worker's file for another's on every
// call.
func BatchTextCaches() (done func()) {
	if batchesRunning.Add(1) == 1 {
		parser.SetSharedTokenLimit(parser.DefaultSharedTokenBytes)
	}

	return func() {
		// The last batch out gives back what it was allowed beyond the limit.
		if batchesRunning.Add(-1) == 0 {
			parser.SetSharedTokenLimit(tokenLimitNow())
			lineStarts.trim()
			declaredNames.trim()
			codeMemo.trim()
			includePaths.trim()
			braces.trim()
			assignmentMemo[0].trim()
			assignmentMemo[1].trim()
		}
	}
}

// batchesRunning counts the BatchTextCaches calls not yet done.
var batchesRunning atomic.Int32

// effectiveBudget is the budget an insert is held to now. c.mu is held.
func (c *textCache[T]) effectiveBudget() int {
	if c.budget <= 0 || batchesRunning.Load() > 0 {
		return textCacheBytes
	}

	return c.budget
}

// trim drops the oldest texts until the cache is within its budget.
func (c *textCache[T]) trim() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.evictFrom(c.next, -1, c.effectiveBudget())
}

// evictFrom drops texts oldest first, from slot k, until held fits budget,
// never dropping slot keep. c.mu is held.
func (c *textCache[T]) evictFrom(k, keep, budget int) {
	for range textCacheSlots {
		if c.held <= budget {
			return
		}

		if k != keep && c.slots[k].set {
			c.empty(k)
		}

		k = (k + 1) % textCacheSlots
	}
}

// HoldsText reports whether any cache ForgetText clears holds text, for tests.
func HoldsText(text string) bool {
	return lineStarts.holds(text) || declaredNames.holds(text) || codeMemo.holds(text) ||
		includePaths.holds(text) || braces.holds(text) ||
		assignmentMemo[0].holds(text) || assignmentMemo[1].holds(text)
}

func (c *textCache[T]) holds(text string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	for i := range c.slots {
		if s := &c.slots[i]; s.set && s.content == text {
			return true
		}
	}

	return false
}

// forget drops text and its value, if held.
func (c *textCache[T]) forget(text string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	for i := range c.slots {
		if s := &c.slots[i]; s.set && len(s.content) == len(text) && s.content == text {
			c.empty(i)

			return
		}
	}
}

// empty clears slot k. c.mu is held.
func (c *textCache[T]) empty(k int) {
	var zero T

	c.held -= c.slots[k].bytes
	c.slots[k].content, c.slots[k].value, c.slots[k].bytes, c.slots[k].set, c.slots[k].used = "", zero, 0, false, false
}

func (c *textCache[T]) setBudget(bytes int) (prev int) {
	c.mu.Lock()
	prev, c.budget = c.budget, bytes
	c.mu.Unlock()

	return prev
}

// textCache remembers a value derived from each of the texts asked about most
// recently, keeping at most textCacheSlots texts and textCacheBytes of them.
type textCache[T any] struct {
	size   func(T) int // the bytes a value holds beyond its text
	budget int         // textCacheBytes when zero; see LimitTextCaches
	mu     sync.Mutex
	next   int
	held   int
	slots  [textCacheSlots]struct {
		content string
		value   T
		bytes   int
		set     bool
		used    bool // asked for since it was stored or last passed over
	}
}

// of is build(content), from the cache when content was asked about recently.
func (c *textCache[T]) of(content string, build func(string) T) T {
	c.mu.Lock()
	for i := range c.slots {
		if s := &c.slots[i]; s.set && len(s.content) == len(content) && s.content == content {
			// The caller's copy is kept from here on. A file read again is
			// equal text at another address, and comparing the two costs a walk
			// of the whole text at every lookup, for as long as the older copy
			// stayed: a second scan of one large file took four times the first.
			s.content = content

			v := s.value
			s.used = true
			c.mu.Unlock()

			return v
		}
	}
	c.mu.Unlock()

	v := build(content)

	n := len(content)
	if c.size != nil {
		n += c.size(v)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	budget := c.effectiveBudget()

	// Another goroutine may have built it meanwhile: one slot per text.
	for i := range c.slots {
		if s := &c.slots[i]; s.set && len(s.content) == len(content) && s.content == content {
			return s.value
		}
	}

	// The oldest text gives up its slot, but one asked for since it was last
	// passed over is passed over once more: by age alone, a file still being
	// asked about was dropped after 64 others and read again.
	for c.slots[c.next].used {
		c.slots[c.next].used = false
		c.next = (c.next + 1) % textCacheSlots
	}

	at := c.next
	c.held += n - c.slots[at].bytes

	c.slots[at].content, c.slots[at].value, c.slots[at].bytes, c.slots[at].set = content, v, n, true
	c.next = (at + 1) % textCacheSlots

	// Over budget: drop the oldest texts until it fits. The newest is kept
	// even when it alone is over: a file that large is the one whose table is
	// most expensive to rebuild on every call.
	c.evictFrom(c.next, at, budget)

	return v
}

// guardedInstanceOf is the components a type check guarding the call names
// for variable: inside `<cfif checkForInstanceOf( arguments.event,
// "mura.MuraScope" )>` Mura's pluginManager calls arguments.event.event(),
// which the MuraScope declares and the event it is otherwise handed does not.
// isInstanceOf() and Mura's utility.checkForInstanceOf() are read, under the
// rules existsCheckGuarding applies.
func (r *Resolver) guardedInstanceOf(pr *parser.ParseResult, variable, funcName string, line int) []string {
	text, start, ok := guardText(pr, variable, funcName, line)
	if !ok {
		return nil
	}

	if !mentions(text, "InstanceOf") {
		return nil
	}

	var comps []string

	end := start + len(text)

	for _, g := range instanceGuards(r.guardCalls(pr, start, end, instanceGuardNames...), variable) {
		if guards(text, g.start-start, g.end-start) {
			comps = append(comps, g.comp)
		}
	}

	return comps
}

// existsGuards are the [start, end) offsets of the checks among calls that
// variable has a member funcName: structKeyExists( variable, "funcName" ),
// variable.keyExists( "funcName" ) and isDefined( "variable.funcName" ). A
// check's start is its function's name, or the variable's for keyExists.
// content is the text the calls were read from.
func existsGuards(content string, calls []parsedCall, variable, funcName string) [][2]int {
	var out [][2]int

	for _, c := range calls {
		pieces := c.pieces()

		switch strings.ToLower(c.name().Value) {
		case "structkeyexists":
			if len(pieces) == 2 && spells(pieces[0], variable) && soleStringIs(pieces[1], funcName) {
				out = append(out, [2]int{c.name().Offset, c.end()})
			}
		case "keyexists":
			if len(pieces) != 1 || !soleStringIs(pieces[0], funcName) {
				continue
			}

			if start, ok := receiverWrittenBefore(content, c.name().Offset, variable); ok {
				out = append(out, [2]int{start, c.end()})
			}
		default:
			if len(pieces) == 1 && soleStringIs(pieces[0], variable+"."+funcName) {
				out = append(out, [2]int{c.name().Offset, c.end()})
			}
		}
	}

	return out
}

// receiverWrittenBefore is where variable starts when content holds it, and
// a dot, just before the called name at offset at: `variable.keyExists(`,
// with space allowed around the dot, ignoring case. The variable is a whole
// name, not the tail of a longer one.
func receiverWrittenBefore(content string, at int, variable string) (int, bool) {
	before := strings.TrimRight(content[:at], " \t\r\n")
	if !strings.HasSuffix(before, ".") {
		return 0, false
	}

	before = strings.TrimRight(before[:len(before)-1], " \t\r\n")

	start := len(before) - len(variable)
	if variable == "" || start < 0 || !strings.EqualFold(before[start:], variable) {
		return 0, false
	}

	if start > 0 && (lex.IsWord(before[start-1]) || before[start-1] == '.') {
		return 0, false
	}

	return start, true
}

// instanceGuard is one isInstanceOf or checkForInstanceOf check of a
// variable: where it is, and the component it names.
type instanceGuard struct {
	start, end int
	comp       string
}

// instanceGuards are the checks among calls that variable is an instance of
// a component: isInstanceOf( variable, "a.b.C" ) or Mura's
// checkForInstanceOf( variable, "a.b.C" ), which may be called on a
// qualifier (variables.utility.checkForInstanceOf).
func instanceGuards(calls []parsedCall, variable string) []instanceGuard {
	var out []instanceGuard

	for _, c := range calls {
		pieces := c.pieces()
		if len(pieces) != 2 || !spells(pieces[0], variable) {
			continue
		}

		if comp, ok := soleString(pieces[1]); ok && comp != "" && strings.IndexFunc(comp, func(r rune) bool { return r != '.' && !isWordRune(r) }) < 0 {
			out = append(out, instanceGuard{start: c.name().Offset, end: c.end(), comp: comp})
		}
	}

	return out
}

// directCallbackGuard recognises an optional callback even when the receiver
// has no known component. Require the check to be the whole condition and
// the call to start the block, with no intervening writes or other statements.
func (r *Resolver) directCallbackGuard(pr *parser.ParseResult, call *parser.CallSite) string {
	if pr == nil || !call.HasSpan || len(call.Chain) != 0 || int(call.StartByte) > len(pr.Content) {
		return ""
	}

	at, ok := receiverWrittenBefore(pr.Content, int(call.StartByte), call.Variable)
	if !ok {
		return ""
	}

	if guard := callableGuard(pr, call, at); guard != "" {
		return guard
	}

	const space = " \t\r\n"

	prefix := strings.TrimRight(pr.Content[:at], space)
	if trimmed, ok := strings.CutSuffix(prefix, "="); ok && !strings.HasSuffix(trimmed, "=") && !strings.HasSuffix(trimmed, "!") && !strings.HasSuffix(trimmed, "<") && !strings.HasSuffix(trimmed, ">") {
		// Only the last few thousand bytes are searched: between a block's
		// brace and a target stands the target, and perhaps a comment. A
		// template of assignments and no braces was searched from its top at
		// every call.
		from := max(0, len(trimmed)-maxBeforeTarget)
		if brace := strings.LastIndexByte(trimmed[from:], '{'); brace >= 0 && isSimpleAssignLHS(trimmed[from+brace+1:]) {
			prefix = trimmed[:from+brace+1]
		}
	} else if hasWordSuffix(prefix, "return") {
		prefix = strings.TrimRight(prefix[:len(prefix)-len("return")], space)
	}

	before, ok := strings.CutSuffix(prefix, "{")
	if !ok {
		return ""
	}

	before, ok = strings.CutSuffix(strings.TrimRight(before, space), ")")
	if !ok {
		return ""
	}

	// Only a check ending just before the condition's closing parenthesis
	// can guard this call. Keep offsets relative to the full source.
	end := len(strings.TrimRight(before, space))
	calls := r.existsChecks(pr, call.FuncName, 0, end)

	for _, m := range existsGuards(pr.Content, calls, call.Variable, call.FuncName) {
		if m[1] != end {
			continue
		}

		head, open := strings.CutSuffix(strings.TrimRight(pr.Content[:m[0]], space), "(")
		if open && hasWordSuffix(strings.TrimRight(head, space), "if") {
			return pr.Content[m[0]:end]
		}
	}

	return ""
}

// maxBeforeTarget is how far back from an assignment's `=` its block's brace
// is looked for.
const maxBeforeTarget = 4 << 10

// isSimpleAssignLHS reports whether s is a single assignment target immediately
// after `{`, such as `x`, `var x`, or `local.results.data`. It reads no further
// than the first token a target cannot hold: s runs to the call being checked,
// which in a long function is all of it.
func isSimpleAssignLHS(s string) bool {
	sc := parser.NewSourceScanner(s)

	tok := sc.NextSkipComments()
	if tok.Kind == parser.TokIdent && strings.EqualFold(tok.Value, "var") {
		tok = sc.NextSkipComments()
	}

	for {
		if tok.Kind != parser.TokIdent {
			return false
		}

		switch tok = sc.NextSkipComments(); tok.Kind {
		case parser.TokEOF:
			return true
		case parser.TokDot:
			tok = sc.NextSkipComments()
		default:
			return false
		}
	}
}
