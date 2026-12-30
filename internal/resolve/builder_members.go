package resolve

import (
	"iter"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
)

// Two cborm facts the stubs cannot state, both from cborm's BaseBuilder and
// CriteriaBuilder source:
//
//   - `when( test, target )` hands its closure the current builder: "the
//     closure to execute if test is true, it receives the current criteria as
//     the argument". ContentBox writes `newCriteria().when( len( search ),
//     function( c ){ c.$or( c.restrictions.like( … ) ) } )`, and the closure's
//     parameter has no declared type to read.
//   - a builder's `restrictions` is a cborm.models.criterion.Restrictions
//     (this.restrictions, assigned from an argument the stub cannot follow).
//
// The closure rule applies only to a closure written as an argument of `when`
// on a chain that is still a builder: newCriteria() followed by builder
// methods, as isNewCriteriaChain reads one, or a local assigned such a chain.

const (
	builderComponent      = "cborm.models.criterion.CriteriaBuilder"
	restrictionsComponent = "cborm.models.criterion.Restrictions"
)

// closureSpan is a function literal with parameters, the lines of its body and
// whether it is the target of a builder's when(). The body is the braces and
// what they hold, or an arrow's expression.
type closureSpan struct {
	params       []string // lowercased
	types        []string // each parameter's declared type, "" for none
	start, end   int      // body lines
	from, to     int      // byte interval, end exclusive
	functionFrom int
	builder      bool
}

// closureParamBuilder is the builder component when name is the first
// parameter of the innermost closure around line that is a builder chain's
// when() target, or "".
func (r *Resolver) closureParamBuilder(name string, line uint32, pr *parser.ParseResult, call *parser.CallSite) string {
	name = strings.ToLower(strings.TrimPrefix(strings.ToLower(name), "arguments."))
	if name == "" || strings.Contains(name, ".") {
		return ""
	}

	var best *closureSpan

	consider := func(s *closureSpan) {
		if int(line) >= s.start && int(line) <= s.end && (best == nil || s.to-s.from < best.to-best.from) {
			best = s
		}
	}

	spans := r.closuresOf(pr)

	if call != nil && call.HasSpan {
		for s := range r.closuresHolding(pr, int(call.StartByte)) {
			consider(s)
		}
	} else {
		for i := range spans {
			consider(&spans[i])
		}
	}
	// A line-only request cannot identify sibling or nested same-line closures.
	if best != nil && (call == nil || !call.HasSpan) {
		for i := range spans {
			s := &spans[i]
			if int(line) >= s.start && int(line) <= s.end && s.from != best.from &&
				(s.to <= best.from || s.from >= best.to || s.start == best.start && s.end == best.end) {
				return ""
			}
		}
	}

	if best == nil || !best.builder || len(best.params) == 0 || best.params[0] != name {
		return ""
	}

	if call != nil && call.HasSpan && !callbackParameterStable(pr.Content, best.from, int(call.StartByte), name) {
		return ""
	}

	return builderComponent
}

// isBuilderComponent reports whether comp is cborm's criteria builder or one
// that extends it.
func isBuilderComponent(comp string) bool {
	if comp == "" {
		return false
	}

	for alt := range strings.SplitSeq(comp, "|") {
		p := strings.ToLower(filepath.ToSlash(alt))
		p = strings.ReplaceAll(p, ".", "/")

		if !strings.HasSuffix(p, "criterion/criteriabuilder") && !strings.HasSuffix(p, "criterion/basebuilder") &&
			!strings.HasSuffix(p, "criterion/detachedcriteriabuilder") && !strings.HasSuffix(p, "criterion/criteriabuilder.cfc") &&
			!strings.HasSuffix(p, "criterion/basebuilder.cfc") && !strings.HasSuffix(p, "criterion/detachedcriteriabuilder.cfc") {
			return false
		}
	}

	return true
}

// closuresOf stays per view, unlike the loop and guard spans: whether a
// closure is a builder's is resolved under the view's mappings.
func (r *Resolver) closuresOf(pr *parser.ParseResult) []closureSpan {
	return r.closureCache.get(&r.mu, pr, func() []closureSpan {
		// A file with no closure syntax has none: tokenizing it to find out
		// was most of what this cost on files of plain functions.
		if !hasClosureSyntax(pr.Content) {
			return nil
		}

		return r.findClosures(pr, r.fileTokens(pr))
	})
}

// closureReach is a closure and the furthest any closure whose body starts no
// later ends.
type closureReach struct {
	closure *closureSpan
	reach   int
}

// closuresHolding yields the closures whose body holds the byte at, those that
// start last first: a file of callbacks was read through whole for every call.
func (r *Resolver) closuresHolding(pr *parser.ParseResult, at int) iter.Seq[*closureSpan] {
	spans, _ := pr.Memo("closureReach", func() any {
		closures := r.closuresOf(pr)
		out := make([]closureReach, len(closures))

		for i := range closures {
			out[i].closure = &closures[i]
		}

		slices.SortStableFunc(out, func(a, b closureReach) int { return a.closure.from - b.closure.from })

		reach := 0
		for i := range out {
			reach = max(reach, out[i].closure.to)
			out[i].reach = reach
		}

		return out
	}).([]closureReach)

	return func(yield func(*closureSpan) bool) {
		for i := sort.Search(len(spans), func(i int) bool { return spans[i].closure.from > at }) - 1; i >= 0 && spans[i].reach > at; i-- {
			if s := spans[i].closure; at < s.to && !yield(s) {
				return
			}
		}
	}
}

func (r *Resolver) findClosures(pr *parser.ParseResult, tokens []parser.Token) []closureSpan {
	var out []closureSpan

	ends := groupEnds(tokens)

	// chained is where the expression body last read ends, and chainedTo the
	// token it was read to: `a => b => …` ends each body at one place.
	chained, chainedTo := -1, -1

	for i := 0; i+2 < len(tokens); i++ {
		body, paramsFrom, paramsTo := -1, -1, -1

		switch {
		case strings.EqualFold(tokens[i].Value, "function") && tokens[i+1].Kind == parser.TokLParen:
			endParams := int(ends[i+1])
			if endParams >= 0 && endParams+1 < len(tokens) && tokens[endParams+1].Kind == parser.TokLBrace {
				body, paramsFrom, paramsTo = endParams+1, i+2, endParams
			}
		case tokens[i].Kind == parser.TokLParen:
			endParams := int(ends[i])
			if endParams >= 0 && endParams+3 < len(tokens) && tokens[endParams+1].Kind == parser.TokEquals && tokens[endParams+2].Kind == parser.TokGT {
				body, paramsFrom, paramsTo = endParams+3, i+1, endParams
			}
		case tokens[i].Kind == parser.TokIdent && tokens[i+1].Kind == parser.TokEquals && tokens[i+2].Kind == parser.TokGT && i+3 < len(tokens):
			if i == 0 || tokens[i-1].Kind != parser.TokDot {
				body, paramsFrom, paramsTo = i+3, i, i+1
			}
		}

		if body < 0 {
			continue
		}

		span := closureSpan{start: int(tokens[body].Line), from: tokens[body].Offset, functionFrom: tokens[i].Offset}

		if tokens[body].Kind == parser.TokLBrace {
			closeBrace := int(ends[body])
			if closeBrace < 0 {
				continue
			}

			span.end, span.to = int(tokens[closeBrace].Line), tokens[closeBrace].Offset+1
		} else {
			if body >= chained {
				chained = expressionBodyEnd(pr.Content, tokens, ends, body)
				chainedTo = len(pr.Content)

				if chained < len(tokens) {
					chainedTo = tokens[chained].Offset
				}
			}

			span.end, span.to = int(tokens[max(chained-1, body)].Line), chainedTo
		}

		span.params, span.types = typedParams(tokens[paramsFrom:paramsTo])
		span.builder = r.isBuilderWhenTarget(tokens, i, pr, span.start)

		out = append(out, span)
	}

	return out
}

// expressionBodyEnd is the index of the token after the expression an arrow at
// tokens[body-1] has for its body: the comma, closing bracket or semicolon that
// ends it, the first token of the next statement, or len(tokens).
func expressionBodyEnd(content string, tokens []parser.Token, ends []int32, body int) int {
	brackets := 0

	for i := body; i < len(tokens); i++ {
		if i > body && brackets == 0 && parser.NewlineEndsStatement(content, tokens[i-1], tokens[i]) {
			return i
		}

		switch tokens[i].Kind {
		case parser.TokLParen, parser.TokLBrace:
			if ends[i] < 0 {
				return len(tokens)
			}

			i = int(ends[i])
		case parser.TokLBracket:
			brackets++
		case parser.TokRBracket:
			if brackets == 0 {
				return i
			}

			brackets--
		case parser.TokComma:
			if brackets == 0 {
				return i
			}
		case parser.TokRParen, parser.TokRBrace, parser.TokSemicolon:
			return i
		default:
		}
	}

	return len(tokens)
}

// groupEnds is, at the index of each `(` and `{`, the index producerGroupEnd
// finds for it, -1 for one never closed, and 0 at any other token. One pass
// finds them all: asked bracket by bracket, a file of functions nested in
// calls was read once more for each level.
func groupEnds(tokens []parser.Token) []int32 {
	var parens, braces []int32

	ends := make([]int32, len(tokens))

	open := func(stack *[]int32, i int) {
		ends[i] = -1
		*stack = append(*stack, conv.Int32(i))
	}

	closing := func(stack *[]int32, i int) {
		if n := len(*stack); n > 0 {
			ends[(*stack)[n-1]] = conv.Int32(i)
			*stack = (*stack)[:n-1]
		}
	}

	for i := range tokens {
		switch tokens[i].Kind {
		case parser.TokLParen:
			open(&parens, i)
		case parser.TokRParen:
			closing(&parens, i)
		case parser.TokLBrace:
			open(&braces, i)
		case parser.TokRBrace:
			closing(&braces, i)
		default:
		}
	}

	return ends
}

// paramNames are the parameter names of a function's parameter list.
func paramNames(tokens []parser.Token) []string {
	names, _ := typedParams(tokens)

	return names
}

// typedParams are the parameter names of a function's parameter list, and the
// type each declares: in each comma-separated piece, the identifier before a
// default's `=`, or the last, and the dotted name before it.
func typedParams(tokens []parser.Token) (names, types []string) {
	for _, piece := range producerSplit(tokens) {
		if len(piece) > 0 && isWord(piece[0], "required") {
			piece = piece[1:]
		}

		name, at := "", 0

		for i, t := range piece {
			if t.Kind == parser.TokEquals {
				break
			}

			if t.Kind == parser.TokIdent {
				name, at = t.Value, i
			}
		}

		if name != "" {
			names = append(names, strings.ToLower(name))
			types = append(types, strings.ReplaceAll(producerText(piece[:at]), " ", ""))
		}
	}

	return names, types
}

// isBuilderWhenTarget reports whether the function literal at tokens[fn] is an
// argument of a when() call whose receiver is a builder chain.
func (r *Resolver) isBuilderWhenTarget(tokens []parser.Token, fn int, pr *parser.ParseResult, bodyLine int) bool {
	// Walk back to the unmatched `(` of the call the literal is an argument of.
	depth := 0
	open := -1

	for j := fn - 1; j >= 0 && open < 0; j-- {
		switch tokens[j].Kind {
		case parser.TokRParen, parser.TokRBracket, parser.TokRBrace:
			depth++
		case parser.TokLParen, parser.TokLBracket, parser.TokLBrace:
			if depth == 0 {
				if tokens[j].Kind != parser.TokLParen {
					return false
				}

				open = j
			} else {
				depth--
			}
		case parser.TokSemicolon:
			if depth == 0 {
				return false
			}
		default:
		}
	}

	if open < 2 || !strings.EqualFold(tokens[open-1].Value, "when") || tokens[open-2].Kind != parser.TokDot {
		return false
	}

	return r.builderChainEndingAt(tokens, open-2, pr, bodyLine)
}

// builderChainEndingAt reports whether the chain written before the dot at
// tokens[dot] is a builder: newCriteria() and builder methods, or a local
// assigned one.
func (r *Resolver) builderChainEndingAt(tokens []parser.Token, dot int, pr *parser.ParseResult, line int) bool {
	end := dot // exclusive end of the chain

	start := end

	for start > 0 {
		j := start - 1

		switch tokens[j].Kind {
		case parser.TokRParen:
			depth := 0

			for ; j >= 0; j-- {
				if tokens[j].Kind == parser.TokRParen {
					depth++
				} else if tokens[j].Kind == parser.TokLParen {
					depth--
					if depth == 0 {
						break
					}
				}
			}

			if j < 1 || tokens[j-1].Kind != parser.TokIdent {
				return false
			}

			start = j - 1
		case parser.TokIdent:
			start = j
		default:
			return false
		}

		if start > 0 && tokens[start-1].Kind == parser.TokDot {
			start--

			continue
		}

		break
	}

	chain := tokens[start:end]
	if isNewCriteriaChain(chain, r.isBuilderMethod) || r.resourceCriteria(pr, chain) || r.criteriaArgumentChain(pr, chain) || r.serviceNewCriteriaChain(pr, chain, line) {
		return true
	}

	// A local holding a builder: `var c = newCriteria(); c.when( … )`.
	if len(chain) > 0 && chain[0].Kind == parser.TokIdent && (len(chain) == 1 || chain[1].Kind == parser.TokDot) {
		scope, ok := enclosingScope(pr, conv.Uint32(line))
		if !ok {
			return false
		}

		rhs, assigned := r.localAssignmentIn(pr, chain[0].Value, scope.Start, line)
		if !assigned || (!isNewCriteriaChain(producerTokens(rhs), r.isBuilderMethod) && !r.resourceCriteria(pr, producerTokens(rhs)) && !optionalCriteria(pr, chain[0].Value, line)) {
			return false
		}

		return isNewCriteriaChain(append(producerTokens("newCriteria()"), chain[1:]...), r.isBuilderMethod)
	}

	return false
}

// serviceNewCriteriaChain reports whether chain starts with a resolved service
// receiver calling newCriteria() whose return type is a criteria builder,
// followed only by builder methods (e.g. variables.statsService.newCriteria()).
func (r *Resolver) serviceNewCriteriaChain(pr *parser.ParseResult, chain []parser.Token, line int) bool {
	if pr == nil || !pr.URI.IsFile() {
		return false
	}

	dotIdx := -1

	for i := 1; i+2 < len(chain); i++ {
		if chain[i].Kind == parser.TokDot && strings.EqualFold(chain[i+1].Value, "newCriteria") && chain[i+2].Kind == parser.TokLParen {
			dotIdx = i

			break
		}
	}

	if dotIdx < 1 || !isNewCriteriaChain(chain[dotIdx+1:], r.isBuilderMethod) {
		return false
	}

	recv := producerPath(chain[:dotIdx])
	if recv == "" {
		return false
	}

	baseDir := filepath.Dir(fileuri.Path(pr.URI))
	lookupVar := parser.StripReceiverScope(recv)
	scope := parser.ReceiverRefScope(recv)

	comp := ""
	if ref := funcScopedRef(pr, conv.Uint32(line), lookupVar, scope); ref != nil {
		comp = ref.Component
	} else if ref := fileRefAfterDefault(pr, conv.Uint32(line), recv, lookupVar, scope, "", nil, nil); ref != nil {
		comp = ref.Component
	} else if pr.Extends != "" {
		r.walkExtendsRefs(pr.Extends, baseDir, lookupVar, func(ref *parser.ComponentRef, _ string) bool {
			if ref != nil && ref.Component != "" {
				comp = ref.Component

				return false
			}

			return true
		})
	}

	if comp == "" {
		comp, _, _ = r.matchResolver(recv, nil, nil)
	}

	if comp == "" {
		return false
	}

	fd := r.ResolveFunc(comp, "newCriteria", baseDir)
	if fd == nil {
		return false
	}

	return isBuilderComponent(r.ReturnComponentOf(fd))
}

// builderMember types a closure's builder parameter (`c` in `when( test,
// function( c ){ … } )`) and a builder's `restrictions`.
func (r *Resolver) builderMember(variable string, line uint32, caller, funcName string, pr *parser.ParseResult, baseDir string, tr *callTrace, ctx lookupCtx) string {
	if pr == nil || strings.ContainsAny(variable, "[(") {
		return ""
	}

	if root, member, ok := strings.CutLast(variable, "."); ok && strings.EqualFold(member, "restrictions") && !isScopeWord(root) && (!strings.Contains(root, ".") || strings.HasPrefix(strings.ToLower(root), "arguments.")) {
		comp, _ := r.receiverComponentD(root, line, caller, funcName, pr, baseDir, nil, ctx)
		if isBuilderComponent(comp) {
			tr.addf("resolved %q to %q: a criteria builder's restrictions", variable, restrictionsComponent)

			return restrictionsComponent
		}

		return ""
	}

	if comp := r.closureParamBuilder(variable, line, pr, ctx.call); comp != "" {
		if !r.knownCriteriaMember(funcName, baseDir) && r.resourceHandler(pr) {
			return ""
		}

		tr.addf("resolved %q to %q: the builder when() hands its closure", variable, comp)

		return comp
	}

	if (optionalCriteria(pr, variable, int(line)) || r.localResourceCriteria(pr, variable, line) && r.knownCriteriaMember(funcName, baseDir)) && !r.callbackParameterShadows(variable, nil, pr, ctx.call) {
		return builderComponent
	}

	if comp := r.callbackParameterComponent(variable, pr, baseDir, ctx); comp != "" {
		tr.addf("resolved %q to %q from the provider's callback invocation", variable, comp)

		return comp
	}

	return ""
}

// A cborm service accepts an optional existing criteria object in place of
// a fresh builder. Keep general ternaries with an unknown arm unresolved.
func optionalCriteria(pr *parser.ParseResult, name string, line int) bool {
	if !strings.EqualFold(pr.Extends, "cborm.models.VirtualEntityService") || !isIdent(name) {
		return false
	}

	scope, ok := enclosingScope(pr, conv.Uint32(line))
	if !ok || hasWrittenFunc(pr, "newCriteria") {
		return false
	}

	arg := argumentOf(pr, scope.Name, "criteria")
	if arg == nil || arg.Required || (arg.Type != "" && !strings.EqualFold(arg.Type, "any") && !isBuilderComponent(arg.Type)) {
		return false
	}

	a, rhs, ok := lastAssignmentNamed(pr, name, scope.Start, line)
	if !ok || !a.Local {
		return false
	}

	return wheelsTokens(unwrapParens(strings.TrimSpace(rhs))) == wheelsTokens("isNull(arguments.criteria)?newCriteria():arguments.criteria")
}
