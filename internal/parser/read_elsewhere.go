package parser

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
)

// ReadElsewhere reports whether the undeclared variable that fn assigns at the
// byte range at of content is read by another function, by another callback or
// by the code around, none of which gives it a value of their own first: it is
// how the value gets there, and a local of fn, or of the callback the
// assignment is in, would not reach them. beforeEach() sets one for it().
//
// shadows are the functions that declare the name.
func ReadElsewhere(content string, at VarOccurrence, fn *FunctionSpan, spans, shadows []FunctionSpan) bool {
	occs := FindVariableOccurrences(content, content[at.Start:at.End], ScopeVariables, nil, spans, shadows, false)
	b := bodyFinder{content: content, spans: spans, closures: map[int][][2]int{}}
	home := b.around(at.Start)

	if home == nil {
		home = &[2]int{fn.Body, fn.BodyEnd}
	}

	// What the function gives a value of its own: [0] is where, [1] the end of
	// the body that sees it.
	var given [][2]int

	for _, o := range occs {
		if !givesValue(content, o) {
			if !holds(home, o.Start) && (prefixed(content, o.Start) || !slices.ContainsFunc(given, func(g [2]int) bool { return g[0] < o.Start && o.Start < g[1] })) {
				return true
			}

			continue
		}

		// One in a body around home is the same variable.
		if body := b.around(o.Start); body != nil && !holds(body, home[0]) {
			given = append(given, [2]int{o.Start, body[1]})
		}
	}

	return false
}

// bodyFinder finds the bodies of the functions and callbacks in content.
type bodyFinder struct {
	content  string
	spans    []FunctionSpan
	closures map[int][][2]int
}

// around is the innermost body that holds at, nil outside every function.
func (b *bodyFinder) around(at int) *[2]int {
	best := -1

	for i := range b.spans {
		if sp := &b.spans[i]; at >= sp.Body && at <= sp.BodyEnd && (best < 0 || sp.BodyEnd-sp.Body < b.spans[best].BodyEnd-b.spans[best].Body) {
			best = i
		}
	}

	if best < 0 {
		return nil
	}

	sp := &b.spans[best]
	body := [2]int{sp.Body, sp.BodyEnd}

	if sp.Kind == FunctionTag {
		return &body
	}

	found, ok := b.closures[best]
	if !ok {
		found = callbackBodies(b.content[sp.Body:sp.BodyEnd], sp.Body)
		b.closures[best] = found
	}

	for _, c := range found {
		if at >= c[0] && at <= c[1] && c[1]-c[0] < body[1]-body[0] {
			body = c
		}
	}

	return &body
}

// callbackBodies are the bodies of the callbacks written in script, which
// starts at base.
func callbackBodies(script string, base int) [][2]int {
	var out [][2]int

	toks := scriptTokens(script)

	end := func(i int) int {
		if i >= len(toks) {
			return base + len(script)
		}

		return base + toks[i].Offset
	}

	for i, t := range toks {
		switch {
		case t.Kind == TokIdent && strings.EqualFold(t.Value, "function") && (i == 0 || toks[i-1].Kind != TokDot):
			if span, ok := closureBodySpan(toks, i); ok {
				out = append(out, [2]int{end(span[0]), end(span[1])})
			}
		case t.Kind == TokEquals && isArrow(toks, i):
			out = append(out, [2]int{end(i + 1), end(arrowBodyEnd(toks, i))})
		default:
		}
	}

	return out
}

func holds(body *[2]int, at int) bool { return at >= body[0] && at <= body[1] }

// prefixed reports whether the name at at is written with its scope,
// `variables.x`.
func prefixed(content string, at int) bool {
	return strings.HasSuffix(strings.TrimRight(content[:at], " \t\r\n"), ".")
}

// givesValue reports whether the code at o sets the variable rather than reads
// it: `x = 1`, `for ( x in list )`, `catch ( any x )` or `<cfquery name="x">`.
func givesValue(content string, o VarOccurrence) bool {
	if AssignedAt(content, o.End) {
		return true
	}

	after := content[lex.SkipSpace(content, o.End):]
	if lex.HasPrefixFold(after, "in") && len(after) > 2 && !lex.IsIdent(after[2]) {
		return true
	}

	line := content[strings.LastIndexByte(content[:o.Start], '\n')+1 : o.Start]
	line = strings.TrimRight(line, " \t")

	if before, ok := strings.CutSuffix(line, `"`); ok || strings.HasSuffix(line, "'") {
		return strings.HasSuffix(strings.TrimRight(strings.TrimSuffix(before, "'"), " \t"), "=")
	}

	paren := strings.LastIndexByte(line, '(')

	return paren >= 0 && strings.HasPrefix(after, ")") && strings.HasSuffix(strings.ToLower(strings.TrimRight(line[:paren], " \t")), "catch")
}
