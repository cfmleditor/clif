// The names of a function that a line of it can use: not a callback's own.

package parser

import (
	"slices"
	"strings"
)

// VisibleFuncVars is FuncVars for a line of the function: without the names
// written only in callbacks the line is not in, whose variables and parameters
// are their own. A name the function writes anywhere else is kept, whichever
// of the two declares it, and so is every name of a tag function or of one
// whose brackets do not match yet.
func (pr *ParseResult) VisibleFuncVars(scope FuncScope, line int) []string {
	vars := pr.FuncVars(scope.Start, scope.End)
	if len(vars) == 0 {
		return vars
	}

	content, lines := pr.Content, pr.lineStartsTable()
	from, to := lines.Span(scope.Start, scope.End, len(content))
	lineAt, lineEnd := lines.Span(line, line, len(content))

	if from < 0 || lineAt < 0 || !pr.scriptText(from, to) {
		return vars
	}

	others := slices.DeleteFunc(closuresIn(content, from, to), func(sc renameScope) bool {
		return sc.paramsAt < lineEnd && sc.bodyEnd >= lineAt
	})
	if len(others) == 0 {
		return vars
	}

	slices.SortFunc(others, func(a, b renameScope) int { return a.paramsAt - b.paramsAt })

	written := map[string]bool{}
	next, end := 0, -1

	toks := scriptTokens(content[from:to])
	for i, t := range toks {
		at := from + t.Offset
		for next < len(others) && others[next].paramsAt <= at {
			end = max(end, others[next].bodyEnd)
			next++
		}

		if at <= end {
			continue
		}

		switch t.Kind {
		case TokIdent:
			// `row.name` writes a member, `local.name` the variable.
			if i > 1 && toks[i-1].Kind == TokDot && !strings.EqualFold(toks[i-2].Value, "local") && !strings.EqualFold(toks[i-2].Value, "arguments") {
				continue
			}

			written[strings.ToLower(t.Value)] = true
		case TokString:
			// `local[ "x" ]`, and a tag's `name="q"`.
			written[strings.ToLower(strings.Trim(t.Value, `"'`))] = true
		default:
		}
	}

	return slices.DeleteFunc(slices.Clone(vars), func(name string) bool { return !written[strings.ToLower(name)] })
}

// scriptText reports whether content[from:to] is all in one script region.
func (pr *ParseResult) scriptText(from, to int) bool {
	return slices.ContainsFunc(pr.scriptRegions(), func(r Region) bool {
		return r.Kind == RegionScript && r.Offset <= from && to <= r.Offset+len(r.Text)
	})
}

// DeclaresFor is FuncDeclares for call, a call written in the function: not a
// name that only callbacks the call is not in declare.
func (pr *ParseResult) DeclaresFor(call *CallSite, scope FuncScope, name string) bool {
	return pr.FuncDeclares(scope.Start, scope.End, name) && (!call.HasSpan || !pr.callbackNamesAt(int(call.StartByte)).hides(int(call.StartByte), name))
}

// CallsCallbackParameter reports whether call, a bare call in the function, is
// in the body of a callback that takes an argument called name: what the
// callback was passed is called, not a function of the component.
func (pr *ParseResult) CallsCallbackParameter(call *CallSite, scope FuncScope, name string) bool {
	if !call.HasSpan || !pr.FuncDeclares(scope.Start, scope.End, name) {
		return false
	}

	names := pr.callbackNamesAt(int(call.StartByte))

	return names != nil && inRanges(names.params[strings.ToLower(name)], int(call.StartByte))
}

// callbackRead is what DeclaresFor has read of one text, each function once.
type callbackRead struct {
	of    string
	spans []FunctionSpan
	names map[int]*callbackNames // by where the function starts
}

// callbackNamesAt are the callback names of the innermost function at at, or nil.
func (pr *ParseResult) callbackNamesAt(at int) *callbackNames {
	pr.funcVarsMu.Lock()
	defer pr.funcVarsMu.Unlock()

	read := pr.callbacks
	if read == nil || read.of != pr.Content {
		read = &callbackRead{of: pr.Content, spans: pr.FunctionSpans(), names: map[int]*callbackNames{}}
		pr.callbacks = read
	}

	var owner *FunctionSpan

	for i := range read.spans {
		if s := &read.spans[i]; at >= s.Start && at < s.End && (owner == nil || s.Start > owner.Start) {
			owner = s
		}
	}

	if owner == nil {
		return nil
	}

	names, ok := read.names[owner.Start]
	if !ok {
		names = readCallbackNames(pr.Content, owner)
		read.names[owner.Start] = names
	}

	return names
}

// callbackNames are the local variables and arguments the callbacks written in
// a function declare, and the names that may be the function's own as well.
type callbackNames struct {
	in  map[string][][2]int // where the callbacks that declare the name are, in order, none inside another
	own map[string]bool

	params map[string][][2]int // the bodies of those with an argument of the name, in the same way
}

// readCallbackNames reads owner, or returns nil when it is no script function
// or has no callback that declares a name.
func readCallbackNames(content string, owner *FunctionSpan) *callbackNames {
	if owner.Kind == FunctionTag || owner.Body < 0 || owner.Body > owner.BodyEnd || owner.BodyEnd > len(content) {
		return nil
	}

	closures := closuresIn(content, owner.Body, owner.BodyEnd)
	if len(closures) == 0 {
		return nil
	}

	slices.SortFunc(closures, func(a, b renameScope) int { return a.paramsAt - b.paramsAt })

	c := &callbackNames{in: map[string][][2]int{}, own: map[string]bool{}, params: map[string][][2]int{}}

	for _, sc := range closures {
		// One inside a callback that declares the name too is part of it.
		add := func(to map[string][][2]int, name string, from int) {
			if in := to[name]; len(in) == 0 || in[len(in)-1][1] < from {
				to[name] = append(in, [2]int{from, sc.bodyEnd})
			}
		}

		for _, name := range paramNames(sc.params) {
			add(c.in, name, sc.paramsAt)
			add(c.params, name, sc.body)
		}

		toks := scriptTokens(content[sc.body:sc.bodyEnd])
		for name := range declaredIn(toks, 0, len(toks)) {
			add(c.in, strings.ToLower(name), sc.paramsAt)
		}
	}

	for _, name := range paramNames(owner.ParamsText(content)) {
		c.own[name] = true
	}

	toks := scriptTokens(content[owner.Body:owner.BodyEnd])
	for i, t := range toks {
		name := boundName(toks, i)
		if in, ok := c.in[name]; ok && !c.own[name] && !inRanges(in, owner.Body+t.Offset) {
			c.own[name] = true
		}
	}

	return c
}

// inRanges reports whether at is in one of ranges, which are in order.
func inRanges(ranges [][2]int, at int) bool {
	i, found := slices.BinarySearchFunc(ranges, at, func(r [2]int, at int) int { return r[0] - at })

	return found || i > 0 && at <= ranges[i-1][1]
}

// hides reports whether the function names name only as callbacks that at, a
// byte offset, is not in do: `item` of `rows.each( function( item ) { … } )` is
// nothing to what stands outside the callback. A name that may be the
// function's own is not hidden, so false is also the answer where the text does
// not say.
func (c *callbackNames) hides(at int, name string) bool {
	if c == nil {
		return false
	}

	name = strings.ToLower(name)

	return len(c.in[name]) > 0 && !c.own[name] && !inRanges(c.in[name], at)
}

// OtherCallbacks are the callbacks in owner that declare name and that at, a
// byte offset, is in none of, each from its parameters to its end, and whether
// the function may have a variable of the name itself.
func OtherCallbacks(content string, owner *FunctionSpan, at int, name string) (callbacks [][2]int, own bool) {
	c := readCallbackNames(content, owner)
	if c == nil {
		return nil, true
	}

	name = strings.ToLower(name)
	if inRanges(c.in[name], at) {
		return nil, true
	}

	return c.in[name], c.own[name]
}

// boundName is the name toks[i] may give a variable of the function it is in,
// in lower case, or "": a word after another that is no operator, `var x`,
// `any e`, one after `local.` or `arguments.`, one alone in a catch, or a whole
// string. That another word before it is a type or a keyword is not told apart.
func boundName(toks []Token, i int) string {
	name := strings.ToLower(toks[i].Value)

	switch toks[i].Kind {
	case TokString:
		name = strings.Trim(name, `"'`)
		name = strings.TrimPrefix(name, "local.")

		return strings.TrimPrefix(name, "arguments.")
	case TokIdent:
	default:
		return ""
	}

	if i == 0 {
		return ""
	}

	before := &toks[i-1]
	bound := false

	switch before.Kind {
	case TokDot:
		bound = i > 1 && (strings.EqualFold(toks[i-2].Value, "local") || strings.EqualFold(toks[i-2].Value, "arguments"))
	case TokLParen:
		bound = i > 1 && strings.EqualFold(toks[i-2].Value, "catch")
	case TokIdent:
		bound = before.Line == toks[i].Line && !slices.Contains(valueWords, strings.ToLower(before.Value))
	default:
	}

	if !bound {
		return ""
	}

	return name
}

// valueWords are the words a value follows, not a declared name.
var valueWords = []string{
	"return", "in", "case", "throw", "else", "and", "or", "not", "is", "eq", "neq", "gt", "gte", "lt", "lte", "contains", "mod", "xor",
}
