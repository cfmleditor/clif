package parser

import (
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/lex"
)

// maxGroupSearch bounds how far back groupComponent looks for the `(` of a
// group, so that minified code does not read its one line again for each.
const maxGroupSearch = 1024

// memberDot is the offset of the `.` the name tok follows, or -1. A receiver
// that is a value, `( new A() ).save()`, is walked past before its method is
// met, so the method's name reaches the loops on its own. It is on the name's
// line: a `.` at the end of the line above may end a comment.
func (p *scriptParser) memberDot(tok Token) int {
	i := tok.Offset - 1
	for i >= 0 && i < len(p.sc.src) && (p.sc.src[i] == ' ' || p.sc.src[i] == '\t') {
		i--
	}

	// `...f()` spreads what f returns.
	if i < 1 || i >= len(p.sc.src) || p.sc.src[i] != '.' || p.sc.src[i-1] == '.' {
		return -1
	}

	return i
}

// recordGroupMember records a method called on a value, and what is chained
// on it. It was recorded as a call of a function of the page's own. The value
// is what a group constructs, or one whose type is not known.
func (p *scriptParser) recordGroupMember(tok Token, dot int) {
	caller := ""
	if p.inFunc.in && len(p.funcs) > 0 {
		caller = p.currentFunc().Name
	}

	comp := p.groupComponent(dot)

	known := comp != ""
	if !known {
		comp = "$any"
	}

	p.addCall(&CallSite{
		FuncName: tok.Value, Component: comp,
		Line: conv.Uint32(p.baseLine + int(tok.Line)), Caller: caller, Resolved: true,
	})

	argStart := p.sc.PeekSkipComments().Offset
	p.sc.NextSkipComments() // consume (

	if _, ok := p.scanParenBody(); !ok {
		return
	}

	if !known {
		p.recordDynamicChain("", caller)

		return
	}

	hops := []string{p.hopSince(tok.Value, argStart)}

	for p.sc.PeekSkipComments().Kind == TokDot {
		p.sc.NextSkipComments()

		meth := p.sc.PeekSkipComments()
		if meth.Kind != TokIdent {
			return
		}

		p.sc.NextSkipComments()

		if p.sc.PeekSkipComments().Kind != TokLParen {
			return
		}

		p.addCall(&CallSite{
			FuncName: meth.Value, Component: comp, Chain: chainSoFar(hops),
			Line: conv.Uint32(p.baseLine + int(meth.Line)), Caller: caller, Resolved: true,
		})

		argStart = p.sc.PeekSkipComments().Offset
		p.sc.NextSkipComments() // consume (

		if _, ok := p.scanParenBody(); !ok {
			return
		}

		hops = append(hops, p.hopSince(meth.Value, argStart))
	}
}

// groupComponent is the component a group ending just before dot constructs,
// `( new A() )`, or "" for any other value.
func (p *scriptParser) groupComponent(dot int) string {
	src := strings.TrimRight(p.sc.src[max(dot-maxGroupSearch, 0):dot], " \t\r\n?")
	if !strings.HasSuffix(src, ")") {
		return ""
	}

	open := groupOpen(src)
	if open < 0 {
		return ""
	}

	// `f( new A() )` is what f returns.
	if before := strings.TrimRight(src[:open], " \t\r\n"); before != "" && lex.IsIdent(before[len(before)-1]) && !endsInKeyword(before) {
		return ""
	}

	inner := strings.TrimSpace(src[open+1 : len(src)-1])
	if len(inner) < 5 || !lex.HasPrefixFold(inner, "new") || lex.IsIdent(inner[3]) {
		return ""
	}

	// Nothing but the construction: its arguments end the group.
	args := strings.IndexByte(inner, '(')
	if args >= 0 && (inner[len(inner)-1] != ')' || groupOpen(inner) != args) {
		return ""
	}

	outer := p.sc
	defer func() { p.sc = outer }()

	p.sc = NewScanner(inner[3:])

	comp := p.readNewComponentPath()
	if next := p.sc.PeekSkipComments().Kind; next != TokLParen && next != TokEOF {
		return ""
	}

	return comp
}

// groupOpen is the offset of the `(` that the `)` ending s closes, or -1. One
// in a string may pair wrongly, which then reads as no construction.
func groupOpen(s string) int {
	depth := 0

	for i := len(s) - 1; i >= 0; i-- {
		switch s[i] {
		case ')':
			depth++
		case '(':
			depth--
			if depth == 0 {
				return i
			}
		}
	}

	return -1
}

// endsInKeyword reports whether s ends in a word a group can follow without
// being its arguments: `return ( new A() ).save()`.
func endsInKeyword(s string) bool {
	i := len(s)
	for i > 0 && lex.IsIdent(s[i-1]) {
		i--
	}

	return isKeyword(s[i:]) && !identEq(s[i:], "function")
}
