package resolve

import (
	"math"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/cfmleditor/clif/internal/parser"
)

// A positive, exact builtin check establishes a receiver even when its incoming
// type is unknown. The checked value must survive unchanged up to this call.
// Disjunctions, negative/alternative branches and opaque callback effects do
// not establish this contract.
func (r *Resolver) guardedReceiver(variable string, pr *parser.ParseResult, baseDir string, ctx lookupCtx) string {
	if pr == nil || ctx.call == nil || !ctx.call.HasSpan || int(ctx.call.StartByte) > len(pr.Content) {
		return ""
	}

	name := strings.ToLower(variable)

	name = strings.TrimPrefix(strings.TrimPrefix(name, "arguments."), "local.")
	if strings.ContainsAny(name, "[(") {
		return ""
	}

	at := int(ctx.call.StartByte)

	o := r.owner()

	spans := o.typeGuardCache.get(&o.mu, pr, func() []receiverTypeGuard {
		// Every guard is an isInstanceOf() check: a file that never names it
		// has none, and is not tokenized to find that out.
		if parser.IndexFold(pr.Content, "isinstanceof") < 0 {
			return nil
		}

		return receiverTypeGuards(o.fileTokens(pr))
	})

	first, checked := "", false

	for i := range spans {
		guard := &spans[i]
		if !strings.EqualFold(guard.variable, variable) || at < guard.from || at >= guard.to {
			continue
		}

		native := parser.NativeJavaComponent(guard.component)
		if !guard.holdsAt(pr, o.fileTokens, at, name) && (native == "" || !stableJavaRHS(pr, guard.from, at, variable, name)) {
			continue
		}

		if !checked {
			if r.replacesInstanceCheck(ctx.call, pr, baseDir) {
				return ""
			}

			checked = true
		}

		path := r.ComponentPath(guard.component, baseDir)
		if path == "" {
			path = native
		}

		// A value that passed two checks is both types: the one with the
		// method called answers for it, whichever was checked first.
		if path != "" && r.ResolveFunc(path, firstMethod(ctx.call), baseDir) != nil {
			return path
		}

		if first == "" {
			first = path
		}
	}

	return first
}

// firstMethod is the method call makes on its receiver itself.
func firstMethod(call *parser.CallSite) string {
	if len(call.Chain) > 0 {
		return parser.CallHopName(call.Chain[0])
	}

	return call.FuncName
}

// replacesInstanceCheck reports whether isInstanceOf, where call is, may be
// something other than the builtin.
func (r *Resolver) replacesInstanceCheck(call *parser.CallSite, pr *parser.ParseResult, baseDir string) bool {
	if r.bareFunc("isInstanceOf", pr, baseDir, call.Caller) != nil || argumentOf(pr, call.Caller, "isInstanceOf") != nil {
		return true
	}

	scope := pr.FuncScopeAt(int(call.Line))

	return pr.FuncDeclares(max(0, scope.Start), scope.End, "isInstanceOf")
}

func guardValueStable(content string, from, to int, name string) bool {
	if from < 0 || to < from || to > len(content) {
		return false
	}

	return firstUnstable(allTokens(content[from:to]), name, 0) < 0
}

// firstUnstable is the index of the first token after which name may no longer
// hold what it did, or -1: a write to it, a use that hands it or its scope on,
// a function's body, which runs at another time, or an include.
func firstUnstable(tokens []parser.Token, name string, depth int) int {
	if depth > 8 {
		return 0
	}

	root, members := name, []string(nil)
	if strings.Contains(name, ".") {
		parts := strings.Split(name, ".")
		root, members = parts[0], parts[1:]
	}

	for i, t := range tokens {
		if t.Kind == parser.TokString {
			for _, expression := range parser.InterpolatedExpressions(t.Value) {
				if firstUnstable(allTokens(expression), name, depth+1) >= 0 {
					return i
				}
			}

			continue
		}

		if t.Kind != parser.TokIdent {
			continue
		}

		if opaqueUse(tokens, i, members == nil) {
			return i
		}

		if !strings.EqualFold(t.Value, root) {
			continue
		}

		if members == nil && !plainUseStable(tokens, i) || members != nil && !memberUseStable(tokens, i, members) {
			return i
		}
	}

	return -1
}

// opaqueUse reports whether the word at tokens[i] can change any variable: a
// function, an include, or a whole scope handed on.
func opaqueUse(tokens []parser.Token, i int, local bool) bool {
	switch strings.ToLower(tokens[i].Value) {
	case "function", "cfinclude":
		return true
	case "include":
		return i == 0 || tokens[i-1].Kind != parser.TokDot
	case "variables", "this", "caller":
		return i+1 >= len(tokens) || tokens[i+1].Kind != parser.TokDot
	case "arguments", "local":
		return local && (i+1 >= len(tokens) || tokens[i+1].Kind != parser.TokDot)
	default:
		return false
	}
}

// plainUseStable reports whether the use at tokens[i] of an unscoped name (or
// of its arguments. or local. form) leaves it as it is.
func plainUseStable(tokens []parser.Token, i int) bool {
	start := i

	if i > 0 && tokens[i-1].Kind == parser.TokDot {
		if i < 2 || !strings.EqualFold(tokens[i-2].Value, "arguments") && !strings.EqualFold(tokens[i-2].Value, "local") {
			return true
		}

		start = i - 2
	}

	return i+1 < len(tokens) && tokens[i+1].Kind == parser.TokDot || isInstanceCheckArg(tokens, start)
}

// memberUseStable is plainUseStable for a dotted name: every use of its root,
// at tokens[i], must reach the member itself, not a parent of it.
func memberUseStable(tokens []parser.Token, i int, members []string) bool {
	if i > 0 && tokens[i-1].Kind == parser.TokDot {
		return true
	}

	next := i + 1
	for _, part := range members {
		if next+1 >= len(tokens) || tokens[next].Kind != parser.TokDot || tokens[next+1].Kind != parser.TokIdent || !strings.EqualFold(tokens[next+1].Value, part) {
			return false
		}

		next += 2
	}

	return next < len(tokens) && tokens[next].Kind == parser.TokDot || isInstanceCheckArg(tokens, i)
}

// isInstanceCheckArg reports whether tokens[i] begins isInstanceOf's argument.
// The check only reads it.
func isInstanceCheckArg(tokens []parser.Token, i int) bool {
	return i > 1 && tokens[i-1].Kind == parser.TokLParen && strings.EqualFold(tokens[i-2].Value, "isInstanceOf") &&
		(i < 3 || tokens[i-3].Kind != parser.TokDot)
}

type receiverTypeGuard struct {
	variable, component string
	from, to            int
	condFrom, condTo    int

	// life is how long the checked value lasts, read once per guard: read
	// again for each call after it, the time grew with the square of the
	// calls, and with the cube of the guards.
	life *guardLife
	// loops are the file's loop bodies.
	loops *[]byteSpan
}

// guardLife is where, in the text a guard covers, its value stops being known.
type guardLife struct {
	once sync.Once
	// broken is the offset of the first token that may change the value, and
	// brokenEnd that of the token after it. stringy says it is a string,
	// whose expressions may come before the change.
	broken, brokenEnd int
	stringy           bool
	// writes are the offsets of the value's assignments.
	writes []int
}

// holdsAt reports whether the value checked is the one a call at offset at is
// made on.
func (g *receiverTypeGuard) holdsAt(pr *parser.ParseResult, tokensOf func(*parser.ParseResult) []parser.Token, at int, name string) bool {
	g.life.once.Do(func() { g.life.read(g, pr, tokensOf(pr), name) })

	if g.life.broken < at && (!g.life.stringy || at >= g.life.brokenEnd || !guardValueStable(pr.Content, g.life.broken, at, name)) {
		return false
	}

	// A write later in a loop the call is in comes before the call's next turn.
	next, _ := slices.BinarySearch(g.life.writes, at)
	if next == len(g.life.writes) {
		return true
	}

	for _, loop := range *g.loops {
		if loop.from >= at {
			break
		}

		if loop.from >= g.from && g.life.writes[next] < loop.to {
			return false
		}
	}

	return true
}

func (l *guardLife) read(g *receiverTypeGuard, pr *parser.ParseResult, tokens []parser.Token, name string) {
	l.broken = math.MaxInt

	if g.condTo > g.condFrom && firstUnstable(tokensWithin(tokens, g.condFrom, g.condTo), name, 0) >= 0 {
		l.broken = -1

		return
	}

	within := tokensWithin(tokens, g.from, g.to)
	if i := firstUnstable(within, name, 0); i >= 0 {
		l.broken, l.brokenEnd = within[i].Offset, math.MaxInt
		l.stringy = within[i].Kind == parser.TokString

		if i+1 < len(within) {
			l.brokenEnd = within[i+1].Offset
		}
	}

	writes := between(pr.Assignments(), g.from, g.to)
	for i := range writes {
		if writesName(&writes[i], name) {
			l.writes = append(l.writes, writes[i].At)
		}
	}
}

// writesName reports whether a writes name, or a parent of a dotted one.
func writesName(a *parser.Assignment, name string) bool {
	target := strings.ToLower(a.Target)
	if a.Op == parser.AssignAttribute {
		target = strings.ToLower(a.Literal)
	}

	target = strings.TrimPrefix(strings.TrimPrefix(target, "arguments."), "local.")

	return target == name || target != "" && strings.HasPrefix(name, target+".")
}

// tokensWithin is the tokens at offsets [from, to).
func tokensWithin(tokens []parser.Token, from, to int) []parser.Token {
	at := func(offset int) int {
		return sort.Search(len(tokens), func(i int) bool { return tokens[i].Offset >= offset })
	}

	lo, hi := at(from), at(to)
	if lo >= hi {
		return nil
	}

	return tokens[lo:hi]
}

// loopBodies is where each loop's body lies, script and tag, by its start.
func loopBodies(tokens []parser.Token) []byteSpan {
	var (
		out   []byteSpan
		opens []int // indexes in tokens of the brackets still open
		tags  []int // indexes in out of the cfloops still open
	)

	inLoop := map[int]int{} // a loop's { to its index in out
	header := -1            // the ( the last ) closed

	for i, t := range tokens {
		switch t.Kind {
		case parser.TokLParen, parser.TokLBrace:
			opens = append(opens, i)

			if t.Kind == parser.TokLBrace && i > 0 && (isAnyWord(tokens[i-1], "do") ||
				tokens[i-1].Kind == parser.TokRParen && header > 0 && isAnyWord(tokens[header-1], "for", "while", "loop", "cfloop")) {
				inLoop[i] = len(out)
				out = append(out, byteSpan{from: t.Offset, to: math.MaxInt})
			}
		case parser.TokRParen, parser.TokRBrace:
			header = -1

			if len(opens) == 0 {
				continue
			}

			open := opens[len(opens)-1]
			opens = opens[:len(opens)-1]

			if t.Kind == parser.TokRParen {
				header = open
			} else if at, ok := inLoop[open]; ok {
				out[at].to = t.Offset
			}
		case parser.TokLT:
			closing, name, ok := parseTagHead(tokens, i)
			if !ok || !isAnyWord(tokens[name], "cfloop") {
				continue
			}

			if !closing {
				tags = append(tags, len(out))
				out = append(out, byteSpan{from: t.Offset, to: math.MaxInt})
			} else if len(tags) > 0 {
				out[tags[len(tags)-1]].to = t.Offset
				tags = tags[:len(tags)-1]
			}
		default:
		}
	}

	return out
}

func receiverTypeGuards(tokens []parser.Token) []receiverTypeGuard {
	guards := typeGuards(tokens)
	if len(guards) == 0 {
		return nil
	}

	loops := loopBodies(tokens)
	for i := range guards {
		guards[i].life, guards[i].loops = &guardLife{}, &loops
	}

	return guards
}

func typeGuards(tokens []parser.Token) []receiverTypeGuard {
	var result []receiverTypeGuard

	// An assignment to the check's name can replace builtin dispatch. This
	// conservative file-level exclusion also covers literal bracket writes.
	for i, token := range tokens {
		if strings.EqualFold(token.Value, "isInstanceOf") && i+1 < len(tokens) && tokens[i+1].Kind == parser.TokEquals {
			return nil
		}

		if token.Kind == parser.TokString && strings.EqualFold(diString(tokens[i:i+1]), "isInstanceOf") && i+2 < len(tokens) && tokens[i+1].Kind == parser.TokRBracket && tokens[i+2].Kind == parser.TokEquals {
			return nil
		}
	}

	for i, token := range tokens {
		if token.Kind != parser.TokIdent {
			continue
		}

		tag := strings.EqualFold(token.Value, "cfif") && i > 0 && tokens[i-1].Kind == parser.TokLT

		script := strings.EqualFold(token.Value, "if") && (i == 0 || tokens[i-1].Kind != parser.TokDot)
		if !tag && !script {
			continue
		}

		start := i + 1
		if script {
			if start >= len(tokens) || tokens[start].Kind != parser.TokLParen {
				continue
			}

			start++
		}

		delimiter := parser.TokGT
		if script {
			delimiter = parser.TokRParen
		}

		end, checks := positiveGuardConjuncts(tokens, start, delimiter)
		if end < 0 || len(checks) == 0 {
			result = append(result, negativeReceiverTypeGuards(tokens, i, start, delimiter, script)...)

			continue
		}

		to := -1

		if script {
			if end+1 >= len(tokens) || tokens[end+1].Kind != parser.TokLBrace {
				continue
			}

			closing := producerGroupEnd(tokens, end+1, parser.TokLBrace, parser.TokRBrace)
			if closing >= 0 {
				to = tokens[closing].Offset
			}
		} else {
			to = positiveTagEnd(tokens, end+1)
		}

		for _, check := range checks {
			variable, comp, checkEnd := exactInstanceCheck(tokens, check)
			if comp == "" {
				continue
			}

			from := tokens[checkEnd-1].Offset + 1
			if to > from {
				result = append(result, receiverTypeGuard{variable: variable, component: comp, from: from, to: to})
			}
		}
	}

	return result
}

func exactInstanceCheck(tokens []parser.Token, start int) (variable, component string, endIndex int) {
	if start+1 >= len(tokens) || !strings.EqualFold(tokens[start].Value, "isInstanceOf") || tokens[start+1].Kind != parser.TokLParen {
		return "", "", start
	}

	end := producerGroupEnd(tokens, start+1, parser.TokLParen, parser.TokRParen)
	if end < 0 {
		return "", "", start
	}

	pieces := producerSplit(tokens[start+2 : end])
	if len(pieces) != 2 || producerPath(pieces[0]) == "" {
		return "", "", start
	}

	comp := diString(pieces[1])
	if comp == "" || strings.ContainsAny(comp, "#|@") {
		return "", "", start
	}

	return producerPath(pieces[0]), comp, end + 1
}

// Only exact top-level mandatory conjuncts establish identity. A check buried
// in a call, comparison, negation or disjunction does not.
func positiveGuardConjuncts(tokens []parser.Token, start int, delimiter parser.TokenKind) (int, []int) {
	depth, term := 0, start

	var checks []int

	admit := func(end int) {
		_, comp, next := exactInstanceCheck(tokens, term)
		if comp != "" && next == end {
			checks = append(checks, term)
		}
	}

	for i := start; i < len(tokens); i++ {
		t := tokens[i]
		if t.Kind == delimiter && depth == 0 {
			if i == term {
				return -1, nil
			}

			admit(i)

			return i, checks
		}

		if t.Kind == parser.TokPipe || t.Kind == parser.TokSemicolon || strings.EqualFold(t.Value, "or") || strings.EqualFold(t.Value, "xor") {
			return -1, nil
		}

		if depth == 0 && (strings.EqualFold(t.Value, "and") || t.Kind == parser.TokAmpersand && i+1 < len(tokens) && tokens[i+1].Kind == parser.TokAmpersand) {
			if i == term {
				return -1, nil
			}

			admit(i)

			if t.Kind == parser.TokAmpersand {
				i++
			}

			term = i + 1

			continue
		}

		switch t.Kind {
		case parser.TokLParen, parser.TokLBracket:
			depth++
		case parser.TokRParen, parser.TokRBracket:
			depth--
			if depth < 0 {
				return -1, nil
			}
		case parser.TokLBrace, parser.TokRBrace:
			return -1, nil
		default:
		}
	}

	return -1, nil
}

// Every read of a compound receiver's root must reach the exact checked slot.
// Parent reads/escapes, indexed access and replacements may change that slot.
func guardPathStable(content string, from, to int, name string) bool {
	if from < 0 || to < from || to > len(content) {
		return false
	}

	if !strings.Contains(name, ".") {
		return callbackParameterStable(content, from, to, name)
	}

	parts := strings.Split(name, ".")
	tokens := allTokens(content[from:to])

	for i, t := range tokens {
		if t.Kind == parser.TokIdent && strings.EqualFold(t.Value, parts[0]) && !memberUseStable(tokens, i, parts[1:]) {
			return false
		}
	}

	return true
}

func positiveTagEnd(tokens []parser.Token, start int) int {
	depth := 1

	for i := start; i+1 < len(tokens); i++ {
		if tokens[i].Kind != parser.TokLT {
			continue
		}

		next := i + 1

		closing := tokens[next].Kind == parser.TokSlash
		if closing {
			next++
			if next >= len(tokens) {
				return tokens[i].Offset
			}
		}

		if strings.EqualFold(tokens[next].Value, "cfif") {
			if closing {
				depth--
			} else {
				depth++
			}

			if depth == 0 {
				return tokens[i].Offset
			}
		} else if depth == 1 && (strings.EqualFold(tokens[next].Value, "cfelse") || strings.EqualFold(tokens[next].Value, "cfelseif")) {
			return tokens[i].Offset
		}
	}

	return -1
}

// The target of a simple assignment still holds its previous value while the
// RHS runs. Check both sides of the target independently for earlier writes.
func stableJavaRHS(pr *parser.ParseResult, from, at int, variable, name string) bool {
	if !strings.HasPrefix(strings.ToLower(variable), "local.") && !strings.HasPrefix(strings.ToLower(variable), "arguments.") {
		return false
	}

	writes := between(pr.Assignments(), from, at)
	for i := range writes {
		a := &writes[i]
		if a.Operator == "=" && a.StartsStatement() && strings.EqualFold(a.Target, variable) && a.Value[0] <= at && at < a.Value[1] {
			return guardValueStable(pr.Content, from, a.At, name) && guardValueStable(pr.Content, a.Value[0], at, name)
		}
	}

	return false
}
