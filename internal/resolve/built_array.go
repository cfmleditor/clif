package resolve

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/cfmleditor/clif/internal/docs"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

// An array a function builds itself, `a = [ new A() ]` or `a = ids.map( … )`,
// holds what it was built with only while nothing else can have changed it.
// Lucee passes and assigns arrays by reference, so `b = a`, and `fill( a )`
// where fill appends to its parameter, may add anything.

// builtHere reports whether rhs builds a new array whose elements are read from
// the expression itself: a literal, or what map() returns.
func builtHere(rhs string) bool {
	if strings.HasPrefix(strings.TrimSpace(rhs), "[") {
		return true
	}

	_, calls, ok := collectionCallChain(rhs)

	return ok && slices.ContainsFunc(calls, func(c chainCall) bool {
		return strings.EqualFold(c.name, "map") || strings.EqualFold(c.name, "arrayMap")
	})
}

// byteSpan is a range of a file's text.
type byteSpan struct{ from, to int }

// lineSpan is a 0-based line's text.
func lineSpan(content string, line int) byteSpan {
	from, ok := lineOffset(content, line)
	if !ok {
		return byteSpan{len(content), len(content)}
	}

	if n := strings.IndexByte(content[from:], '\n'); n >= 0 {
		return byteSpan{from, from + n}
	}

	return byteSpan{from, len(content)}
}

// arrayLife is what happens to an array after one assignment of it.
type arrayLife struct {
	// closes is where the assignment stops being the only one that reaches a
	// use: the end of the branch, loop or function it is written in.
	closes int
	// changes are where the array is changed, or held by something else that
	// can change it, in order.
	changes []int
	// handed are the calls the array is an argument of. Whether one changes it
	// is read from the function called, which an edit of another file can
	// change, so it is not settled here.
	handed []handedTo
	// rebinds are where the name is assigned again. A use after one reads that
	// assignment, so only a loop carries it back to an earlier use.
	rebinds []int
	// loops are the loops that begin after the assignment.
	loops []byteSpan
}

// handedTo is a call the array is passed to.
type handedTo struct {
	name   string
	at     int
	member bool // called on something: svc.save( a )
}

// maxHandedDefs is how many functions of one name are read to see whether one
// changes its parameter. A name with more is taken to.
const maxHandedDefs = 16

// changesArgument reports whether the function h calls appends to or replaces
// elements of a parameter. A function that cannot be found is taken not to:
// most that are given an array read it.
func (r *Resolver) changesArgument(h handedTo, pr *parser.ParseResult) bool {
	var defs []*parser.FunctionDef

	if h.member {
		if r.Index == nil || r.Index.CountFunctions(h.name) > maxHandedDefs {
			return r.Index != nil
		}

		defs = r.Index.Lookup(h.name)
	} else if fd := r.bareFunc(h.name, pr, filepath.Dir(fileuri.Path(pr.URI))); fd != nil {
		defs = append(defs, fd)
	}

	return slices.ContainsFunc(defs, r.changesParameter)
}

func (r *Resolver) changesParameter(fd *parser.FunctionDef) bool {
	if len(fd.Arguments) == 0 || !fd.URI.IsFile() {
		return false
	}

	pr := r.handlerParse(fileuri.Path(fd.URI))
	if pr == nil {
		return false
	}

	// The whole function, script or tag: a tag one has no braces to go by.
	scope := pr.FuncScopeAt(int(fd.Line))
	if scope.Start == -1 || !strings.EqualFold(scope.Name, fd.Name) {
		return false
	}

	tokens := significantTokens(sourceText(pr.Content, scope.Start, scope.End+1))

	for i := range tokens {
		if tokens[i].Kind != parser.TokIdent || !slices.ContainsFunc(fd.Arguments, func(a parser.Argument) bool { return strings.EqualFold(a.Name, tokens[i].Value) }) {
			continue
		}

		before := i - 1
		if before >= 1 && tokens[before].Kind == parser.TokDot {
			if !isAnyWord(tokens[before-1], "arguments") {
				continue
			}

			before -= 2
		}

		if isArrayMemberMutation(tokens, i) || isArrayIndexedWrite(tokens, i) {
			return true
		}

		if before >= 1 && tokens[before].Kind == parser.TokLParen && tokens[before-1].Kind == parser.TokIdent && isArrayMutatingBuiltin(tokens[before-1].Value) {
			return true
		}
	}

	return false
}

// heldUntil reports whether the array assigned to name by the assignment whose
// target is at `at` and value ends at end still holds only what it was built
// with at use.
func (r *Resolver) heldUntil(pr *parser.ParseResult, name string, at, end int, use byteSpan) bool {
	life := r.lifeOf(pr, name, at, end)
	if use.to > life.closes {
		return false
	}

	changed := func(within byteSpan) bool {
		in := func(at int) bool { return at >= within.from && at < within.to }

		return slices.ContainsFunc(life.changes, in) ||
			slices.ContainsFunc(life.handed, func(h handedTo) bool { return in(h.at) && r.changesArgument(h, pr) })
	}

	if changed(byteSpan{end, use.to}) {
		return false
	}

	// A later turn of a loop runs the use after everything in the loop.
	for _, l := range life.loops {
		if use.to < l.from || use.from >= l.to {
			continue
		}

		if changed(l) || slices.ContainsFunc(life.rebinds, func(at int) bool { return at >= l.from && at < l.to }) {
			return false
		}
	}

	return true
}

// lifeOf is arrayLifeOf, read once per assignment.
func (r *Resolver) lifeOf(pr *parser.ParseResult, name string, at, end int) *arrayLife {
	key := "arrayLife\t" + strings.ToLower(name) + "\t" + strconv.Itoa(at)

	life, _ := pr.Memo(key, func() any { return arrayLifeOf(pr, r.owner().fileTokens(pr), name, at, end) }).(*arrayLife)
	if life == nil {
		return &arrayLife{}
	}

	return life
}

// lifeScan walks the tokens after an assignment.
type lifeScan struct {
	pr     *parser.ParseResult
	tokens []parser.Token
	name   string
	life   *arrayLife
	groups []int        // the open brackets, by token
	tags   []openTag    // the open block tags
	loopAt map[int]bool // the open braces that are a loop's body
}

type openTag struct {
	name string
	at   int
}

func arrayLifeOf(pr *parser.ParseResult, tokens []parser.Token, name string, at, end int) *arrayLife {
	s := &lifeScan{pr: pr, tokens: tokens, name: name, life: &arrayLife{closes: len(pr.Content)}, loopAt: map[int]bool{}}

	target := tokenAt(tokens, at)
	if conditionalStatement(tokens, target) {
		s.life.closes = end

		return s.life
	}

	for i := tokenAt(tokens, end); i < len(tokens); i++ {
		if s.step(i) {
			s.life.closes = tokens[i].Offset

			break
		}
	}

	return s.life
}

// tokenAt is the first token at or after offset.
func tokenAt(tokens []parser.Token, offset int) int {
	i, _ := slices.BinarySearchFunc(tokens, offset, func(t parser.Token, at int) int { return t.Offset - at })

	return i
}

// conditionalStatement reports whether the statement assigning tokens[target]
// is a branch with no braces: `if ( x ) a = [ … ];`.
func conditionalStatement(tokens []parser.Token, target int) bool {
	i := target - 1
	for i >= 0 && (tokens[i].Kind == parser.TokDot || isAnyWord(tokens[i], "var", "local", "variables")) {
		i--
	}

	if i < 0 {
		return false
	}

	if isAnyWord(tokens[i], "else", "do") {
		return true
	}

	if tokens[i].Kind != parser.TokRParen {
		return false
	}

	open := matchingOpenBackward(tokens, i, parser.TokLParen, parser.TokRParen)

	return open > 0 && isAnyWord(tokens[open-1], "if", "for", "while")
}

func isAnyWord(t parser.Token, words ...string) bool {
	return t.Kind == parser.TokIdent && lex.ContainsFold(words, t.Value)
}

// step reads one token, and reports whether the block the assignment is in
// ends there.
func (s *lifeScan) step(i int) bool {
	t := s.tokens[i]

	switch t.Kind {
	case parser.TokLParen, parser.TokLBracket:
		s.groups = append(s.groups, i)
	case parser.TokLBrace:
		s.groups = append(s.groups, i)
		s.loopAt[i] = s.isLoopBody(i)
	case parser.TokRParen, parser.TokRBracket, parser.TokRBrace:
		if len(s.groups) == 0 {
			return true
		}

		open := s.groups[len(s.groups)-1]
		s.groups = s.groups[:len(s.groups)-1]

		if s.loopAt[open] {
			s.life.loops = append(s.life.loops, byteSpan{s.tokens[open].Offset, t.Offset})
		}
	case parser.TokLT:
		return s.tag(i)
	case parser.TokIdent:
		if len(s.groups) == 0 && isAnyWord(t, "case", "default") && i > 0 && s.tokens[i-1].Kind != parser.TokDot {
			return true
		}

		s.use(i)
	default:
	}

	return false
}

func (s *lifeScan) isLoopBody(brace int) bool {
	if brace == 0 {
		return false
	}

	if isAnyWord(s.tokens[brace-1], "do") {
		return true
	}

	if s.tokens[brace-1].Kind != parser.TokRParen {
		return false
	}

	open := matchingOpenBackward(s.tokens, brace-1, parser.TokLParen, parser.TokRParen)

	return open > 0 && isAnyWord(s.tokens[open-1], "for", "while", "loop", "cfloop")
}

// tag reads a block tag, and reports whether it ends the assignment's block.
func (s *lifeScan) tag(i int) bool {
	closing := i+1 < len(s.tokens) && s.tokens[i+1].Kind == parser.TokSlash

	at := i + 1
	if closing {
		at++
	}

	if at >= len(s.tokens) || s.tokens[at].Kind != parser.TokIdent {
		return false
	}

	name := strings.ToLower(s.tokens[at].Value)

	switch name {
	case "cfelse", "cfelseif":
		return len(s.tags) == 0
	case "cfif", "cfloop", "cfcase", "cfdefaultcase", "cftry", "cfcatch", "cffunction", "cfoutput":
	default:
		return false
	}

	if !closing {
		s.tags = append(s.tags, openTag{name, s.tokens[i].Offset})

		return false
	}

	for j, open := range slices.Backward(s.tags) {
		if open.name != name {
			continue
		}

		if name == "cfloop" || name == "cfoutput" {
			s.life.loops = append(s.life.loops, byteSpan{open.at, s.tokens[i].Offset})
		}

		s.tags = s.tags[:j]

		return false
	}

	// A cfoutput around an assignment is not a branch.
	return name != "cfoutput"
}

// use records what the token at i does to the array, when it names it.
func (s *lifeScan) use(i int) {
	if !strings.EqualFold(s.tokens[i].Value, s.name) {
		return
	}

	before := i - 1
	if before >= 1 && s.tokens[before].Kind == parser.TokDot {
		if !isAnyWord(s.tokens[before-1], "local", "variables") {
			return // another object's member
		}

		before -= 2
	}

	switch {
	case isArrayMemberMutation(s.tokens, i) || isArrayIndexedWrite(s.tokens, i):
		s.life.changes = append(s.life.changes, s.tokens[i].Offset)
	case i+1 < len(s.tokens) && (s.tokens[i+1].Kind == parser.TokDot || s.tokens[i+1].Kind == parser.TokLBracket):
		// A member or an element read.
	case isAssignedAt(s.tokens, i+1):
		s.life.rebinds = append(s.life.rebinds, s.tokens[i].Offset)
	case before >= 0:
		s.handOver(before, s.tokens[i].Offset)
	}
}

// handOver records where the array itself, written after the token at before,
// goes when something there could change it: another variable, a literal, or a
// function other than a builtin that only reads it.
func (s *lifeScan) handOver(before, at int) {
	switch s.tokens[before].Kind {
	case parser.TokLParen, parser.TokComma, parser.TokEquals, parser.TokColon, parser.TokLBracket, parser.TokQuestion:
	default:
		return // `in a`, `return a`, an operand
	}

	callee := -1
	if len(s.groups) > 0 && s.tokens[s.groups[len(s.groups)-1]].Kind == parser.TokLParen {
		callee = s.groups[len(s.groups)-1] - 1
	}

	if callee < 0 || s.tokens[callee].Kind != parser.TokIdent {
		s.life.changes = append(s.life.changes, at)

		return
	}

	name := s.tokens[callee].Value
	member := callee > 0 && s.tokens[callee-1].Kind == parser.TokDot

	switch {
	case !member && isAnyWord(s.tokens[callee], "if", "while", "for", "switch", "return"):
	case !member && isArrayMutatingBuiltin(name) && !s.pr.Declares(name):
		s.life.changes = append(s.life.changes, at)
	case !member && docs.IsBuiltinFunction(name) && !s.pr.Declares(name):
	default:
		s.life.handed = append(s.life.handed, handedTo{name: name, at: at, member: member})
	}
}
