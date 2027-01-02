package lint

import (
	"sort"

	"github.com/cfmleditor/clif/internal/parser"
)

// closureParams holds the parameters of a function's callbacks, lowercased,
// each with the spans, from its list to the end of the body, where it is one.
type closureParams map[string][][2]int

// at reports whether a callback holding offset takes name.
func (p closureParams) at(name string, offset int) bool {
	for _, span := range p[name] {
		if span[0] <= offset && offset < span[1] {
			return true
		}
	}

	return false
}

// boundAt reports whether name, lowercased, is at offset what a callback takes
// or a catch binds. A catch's variable outlives its block, so it counts for the
// whole function.
func (a *funcScopeAnalysis) boundAt(name string, offset int) bool {
	return a.catchVars[name] || a.closureParams.at(name, offset)
}

// collectClosureParams records the parameters of the list opening at
// toks[open], a closure's.
func (a *funcScopeAnalysis) collectClosureParams(toks []parser.Token, open, baseOffset int) {
	names := map[string]bool{}
	closing := collectClosureParamNames(toks, open, names)

	a.addClosureParams(toks, open, closing, baseOffset, names)
}

// addClosureParams records names, the parameters of the closure whose list is
// toks[first] to toks[last]. Where the end of its body is not known they count
// for the whole function: a name that may be a parameter is not reported.
func (a *funcScopeAnalysis) addClosureParams(toks []parser.Token, first, last, baseOffset int, names map[string]bool) {
	if len(names) == 0 {
		return
	}

	end := closureEnd(a.locals.closures, toks, last+1, baseOffset)
	if end < 0 {
		for name := range names {
			a.catchVars[name] = true
		}

		return
	}

	if a.closureParams == nil {
		a.closureParams = closureParams{}
	}

	for name := range names {
		a.closureParams[name] = append(a.closureParams[name], [2]int{baseOffset + toks[first].Offset, end})
	}
}

// maxClosureTokens bounds how far closureEnd reads, so that arrows nested in
// arrows are not each read to the end.
const maxClosureTokens = 512

// closureEnd is the offset after the body of the closure whose parameter list
// ends just before toks[i], or -1 when it is not known.
func closureEnd(closures *closureTree, toks []parser.Token, i, baseOffset int) int {
	// `=>`, whose body may be an expression.
	arrow := tokAt(toks, i).Kind == parser.TokEquals && tokAt(toks, i+1).Kind == parser.TokGT
	if arrow {
		i += 2
	}

	limit := min(len(toks), i+maxClosureTokens)

	if !arrow { // the attributes of `function( x ) localmode=true {`
		for i < limit && (toks[i].Kind == parser.TokIdent || toks[i].Kind == parser.TokEquals || toks[i].Kind == parser.TokString) {
			i++
		}
	}

	if i < limit && toks[i].Kind == parser.TokLBrace {
		return closures.endOf(baseOffset + toks[i].Offset)
	}

	if !arrow {
		return -1
	}

	depth := 0

	for start := i; i < limit; i++ {
		switch toks[i].Kind {
		case parser.TokLParen, parser.TokLBracket, parser.TokLBrace:
			depth++
		case parser.TokRParen, parser.TokRBracket, parser.TokRBrace:
			if depth == 0 {
				return baseOffset + toks[i].Offset
			}

			depth--
		case parser.TokComma, parser.TokSemicolon:
			if depth == 0 {
				return baseOffset + toks[i].Offset
			}
		default:
			if depth == 0 && i > start && parser.LineEndsStatement(toks[i-1], toks[i]) {
				return baseOffset + toks[i].Offset
			}
		}
	}

	return -1
}

// endOf is where the closure whose body opens at offset ends, or -1.
func (t *closureTree) endOf(offset int) int {
	if t == nil {
		return -1
	}

	i := sort.Search(len(t.bodies), func(i int) bool { return t.bodies[i][0] >= offset })
	if i < len(t.bodies) && t.bodies[i][0] == offset {
		return t.bodies[i][1]
	}

	return -1
}
