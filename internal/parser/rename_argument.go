package parser

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
)

// An argument's name is part of how its function is called, `f( x = 1 )`, so
// its rename has two halves: the function's own text, which is planned here,
// and its callers', whose arguments CallArguments reads.

// NamedFunctionAt is the innermost named function of spans that holds at, its
// parameters and its body (or parameters alone for interface/abstract methods),
// or nil.
func NamedFunctionAt(spans []FunctionSpan, at int) *FunctionSpan {
	var best *FunctionSpan

	for i := range spans {
		s := &spans[i]
		if s.Kind == FunctionTag || (s.Body < 0 && s.Params < 0) || at < s.Start || at > s.End {
			continue
		}

		if best == nil || s.End-s.Start < best.End-best.Start {
			best = s
		}
	}

	if best != nil {
		if best.Name == "" {
			return nil
		}

		return best
	}

	if fn := innermostTagSpan(spans, at); fn != nil && fn.Name != "" {
		return fn
	}

	return nil
}

// nonCallableParamTypes are CFML parameter types whose values cannot be invoked
// as functions, so a bare call `name(...)` must resolve to a BIF or method.
var nonCallableParamTypes = map[string]bool{
	"numeric": true, "string": true, "boolean": true, "date": true,
	"array": true, "query": true, "xml": true, "binary": true,
	"uuid": true, "guid": true,
}

func argHasNonCallableTypeInParams(paramsText, name string) bool {
	for _, p := range parseParams(paramsText) {
		if strings.EqualFold(p.name, name) {
			return nonCallableParamTypes[strings.ToLower(strings.TrimSpace(p.typ))]
		}
	}

	return false
}

func argHasNonCallableType(content string, fn *FunctionSpan, name string) bool {
	if fn.Kind != FunctionTag {
		return argHasNonCallableTypeInParams(fn.ParamsText(content), name)
	}

	if fn.Body < 0 {
		return false
	}

	for _, tag := range CFTags(content[fn.Body:fn.BodyEnd]) {
		if tag.Name == "cfargument" && !tag.Close {
			if argName, ok := tag.Attr("name"); ok && strings.EqualFold(strings.TrimSpace(argName), name) {
				if typ, ok := tag.Attr("type"); ok {
					return nonCallableParamTypes[strings.ToLower(strings.TrimSpace(typ))]
				}

				return false
			}
		}
	}

	return false
}

// IsArgumentCursor reports whether byte offset at inside fn lies on the
// declaration or an actual reference to argument name (including
// `arguments.name` and `arguments["name"]`), rather than on a member access
// (`obj.name`), struct key (`{ name: 1 }`), named call label, comment, or
// unrelated string literal.
func IsArgumentCursor(content string, spans []FunctionSpan, fn *FunctionSpan, at int, name string) bool {
	if fn == nil || name == "" {
		return false
	}

	w := &renameWalk{name: name, argument: true, mentionOnly: true, taken: map[string]string{}}
	if fn.Body >= 0 {
		w.nested = nestedRanges(spans, fn.Body, fn.BodyEnd)
	}

	if fn.Kind == FunctionTag {
		walkTagFunction(content, fn, w)
	} else {
		w.params(fn.ParamsText(content), fn.Params)

		if fn.Body >= 0 {
			w.walk(content[fn.Body:fn.BodyEnd], fn.Body, false)
		}
	}

	return slices.ContainsFunc(w.ranges, func(rg [2]int) bool { return at >= rg[0] && at <= rg[1] })
}

func isScopeArgumentCursor(content string, spans []FunctionSpan, sc renameScope, at int, name string) bool {
	if name == "" {
		return false
	}

	w := &renameWalk{
		name:        name,
		argument:    true,
		mentionOnly: true,
		taken:       map[string]string{},
		nested:      nestedRanges(spans, sc.body, sc.bodyEnd),
	}
	w.params(sc.params, sc.paramsAt)
	w.walk(content[sc.body:sc.bodyEnd], sc.body, false)

	return slices.ContainsFunc(w.ranges, func(rg [2]int) bool { return at >= rg[0] && at <= rg[1] })
}

// TakesArgument reports whether fn declares the argument name.
func TakesArgument(content string, fn *FunctionSpan, name string) bool {
	return slices.Contains(ArgumentNames(content, fn), strings.ToLower(name))
}

// ArgumentNames are the names of fn's arguments, lowercased.
func ArgumentNames(content string, fn *FunctionSpan) []string {
	if fn.Kind != FunctionTag {
		return paramNames(fn.ParamsText(content))
	}

	if fn.Body < 0 {
		return nil
	}

	var names []string

	for _, tag := range CFTags(content[fn.Body:fn.BodyEnd]) {
		if tag.Name == "cfargument" && !tag.Close {
			if name, ok := tag.Attr("name"); ok {
				names = append(names, strings.ToLower(strings.TrimSpace(name)))
			}
		}
	}

	return names
}

// PlanArgumentRename finds the argument name of fn in its declaration, its
// body and its doc comment. It refuses what PlanLocalRename does, and a use of
// the whole arguments scope, which hands the names on.
func PlanArgumentRename(content string, spans []FunctionSpan, fn *FunctionSpan, name string) (*LocalRename, error) {
	if !TakesArgument(content, fn, name) {
		return nil, NotAVariable("'" + name + "' is not an argument of " + fn.Name + "()")
	}

	w := &renameWalk{
		name:        name,
		argument:    true,
		nonCallable: argHasNonCallableType(content, fn, name),
		taken:       map[string]string{},
	}

	// A method of an interface has no body.
	if fn.Body >= 0 {
		w.nested = nestedRanges(spans, fn.Body, fn.BodyEnd)
	}

	if fn.Kind == FunctionTag {
		walkTagFunction(content, fn, w)
	} else {
		w.params(fn.ParamsText(content), fn.Params)

		if fn.Body >= 0 {
			body := content[fn.Body:fn.BodyEnd]
			if strings.Contains(body, "```") || lex.IndexFold(body, "<cf") >= 0 {
				return nil, refuse("the function holds CF tags")
			}

			w.walk(body, fn.Body, false)
		}
	}

	return w.argumentPlan(content, spans, fn.Start)
}

// argumentPlan is the plan of an argument's rename that the walk found, of a
// function that starts at start, or -1 for one with no doc comment.
func (w *renameWalk) argumentPlan(content string, spans []FunctionSpan, start int) (*LocalRename, error) {
	// A call of the argument is one of a method, where the component has one
	// of its name.
	method := slices.ContainsFunc(spans, func(s FunctionSpan) bool { return strings.EqualFold(s.Name, w.name) })

	switch {
	case w.err != nil:
		return nil, w.err
	case w.called && method:
		return nil, refuse("'" + w.name + "' is also called, and the component has a function of that name")
	case w.called && w.nonCallable:
		return nil, refuse("'" + w.name + "' is also called, and its declared type is not callable")
	case len(w.ranges) == 0:
		return nil, refuse("no use of '" + w.name + "' found")
	}

	if start >= 0 {
		w.ranges = append(w.ranges, docCommentArgument(content, start, w.name)...)
	}

	slices.SortFunc(w.ranges, func(a, b [2]int) int { return a[0] - b[0] })

	return &LocalRename{
		Name:           w.name,
		Ranges:         slices.Compact(w.ranges),
		Taken:          w.taken,
		StatementStart: w.statementStart,
		Called:         w.called,
	}, nil
}

// docCommentArgument is where the doc comment that ends before the function at
// start names the argument: `@x …`, `@x.hint …` and `@param x …`.
func docCommentArgument(content string, start int, name string) [][2]int {
	before := strings.TrimRight(content[:start], " \t\r\n")
	if !strings.HasSuffix(before, "*/") {
		return nil
	}

	open := strings.LastIndex(before, "/*")
	if open < 0 || !strings.HasPrefix(before[open:], "/**") {
		return nil
	}

	var found [][2]int

	add := func(at int) {
		end := at + len(name)
		if end > len(before) || !strings.EqualFold(before[at:end], name) || (end < len(before) && lex.IsIdent(before[end])) {
			return
		}

		found = append(found, [2]int{at, end})
	}

	for at := open; at < len(before); at++ {
		if before[at] != '@' || (at > 0 && lex.IsIdent(before[at-1])) {
			continue
		}

		if lex.HasPrefixFold(before[at:], "@param") && at+len("@param") < len(before) &&
			(before[at+len("@param")] == ' ' || before[at+len("@param")] == '\t') {
			at += len("@param")
			for at < len(before) && (before[at] == ' ' || before[at] == '\t') {
				at++
			}

			add(at)

			continue
		}

		add(at + 1)
	}

	return found
}

// scopeKeyFunctions take a scope and the name of one of its keys.
var scopeKeyFunctions = map[string]bool{
	"structkeyexists": true, "structdelete": true, "structfind": true, "structupdate": true, "structinsert": true,
}

// wholeScopeMethods are the member functions of a struct that read all of its
// keys.
var wholeScopeMethods = map[string]bool{
	"each": true, "map": true, "filter": true, "reduce": true, "some": true, "every": true, "keyarray": true, "keylist": true,
	"append": true, "copy": true, "duplicate": true, "tojson": true, "sort": true, "insert": true, "update": true,
	"keyexists": true, "find": true, "delete": true, "clear": true,
}

// scopeWordAt reports whether toks[i] is the scope, and not a member or a key
// spelled like it.
func scopeWordAt(toks []Token, i int, scope string) bool {
	return toks[i].Kind == TokIdent && strings.EqualFold(toks[i].Value, scope) && (i == 0 || toks[i-1].Kind != TokDot)
}

// argumentScope reads the word `arguments` at toks[i], and refuses the use of
// the whole scope, whose keys are the arguments' names.
func (w *renameWalk) argumentScope(toks []Token, i int, st *bracketState) {
	if !w.argument || !scopeWordAt(toks, i, "arguments") || st.fnDepth > 0 || st.inArrow(i) {
		return
	}

	rest := toks[i+1:]
	if len(rest) == 0 {
		rest = []Token{{Kind: TokEOF}}
	}

	switch rest[0].Kind {
	case TokDot:
		// `arguments.each( … )`, but not `arguments.callback( … )`.
		if len(rest) < 3 || rest[1].Kind != TokIdent || rest[2].Kind != TokLParen || !wholeScopeMethods[strings.ToLower(rest[1].Value)] || keyOfScope(toks, i+4) != "" {
			return
		}
	case TokLBracket:
		// `arguments[ "x" ]` and `arguments[ 1 ]`.
		if len(rest) >= 3 && rest[2].Kind == TokRBracket && (rest[1].Kind == TokNumber || keyOfScope(toks, i+2) != "") {
			return
		}
	case TokComma:
		if keyOfScope(toks, i+2) != "" {
			return
		}
	case TokEquals, TokColon:
		if !equalsPair(toks, i+1) && i > 0 && (toks[i-1].Kind == TokLParen || toks[i-1].Kind == TokComma || toks[i-1].Kind == TokLBrace) {
			return // a label
		}
	default:
	}

	w.fail("the function uses the whole arguments scope, which hands the names of its arguments on")
}

// keyOfScope is the literal key of the arguments scope that the string toks[i]
// is, or "": `arguments[ "x" ]`, `structKeyExists( arguments, "x" )` and
// `arguments.keyExists( "x" )`.
func keyOfScope(toks []Token, i int) string {
	if i < 2 || i >= len(toks) || toks[i].Kind != TokString || len(toks[i].Value) < 2 {
		return ""
	}

	key := stringContent(toks[i].Value)
	if key == "" || strings.ContainsRune(key, '#') {
		return ""
	}

	switch prev := toks[i-1]; {
	case prev.Kind == TokLBracket && scopeWordAt(toks, i-2, "arguments"):
		return key
	case prev.Kind == TokComma && i >= 4 && scopeWordAt(toks, i-2, "arguments") && toks[i-3].Kind == TokLParen &&
		scopeKeyFunctions[strings.ToLower(toks[i-4].Value)]:
		return key
	case prev.Kind == TokLParen && i >= 4 && toks[i-3].Kind == TokDot && scopeWordAt(toks, i-4, "arguments"):
		switch strings.ToLower(toks[i-2].Value) {
		case "keyexists", "find", "delete", "insert", "update":
			return key
		}
	}

	return ""
}

// argumentString reads the string toks[i] for an argument's rename, and
// reports whether it is done with: a key of the arguments scope is renamed.
func (w *renameWalk) argumentString(text string, toks []Token, i, base int, st *bracketState) bool {
	key := keyOfScope(toks, i)

	switch {
	case key == "":
		if !isEvaluated(toks, i) && toks[i].Value != "" && hasQualifiedSQL(toks[i].Value, "arguments", w.name, toks[i].Value[0]) {
			if use := usedBySQL(text, toks, i); use == sqlRenames || use == sqlRefuses {
				w.fail("the function runs a query of queries, whose SQL may read '" + w.name + "' in a way no rename can follow")
			}
		}

		return false
	case !strings.EqualFold(key, w.name):
	case st.fnDepth > 0 || st.inArrow(i):
		w.fail("a function inside this one names '" + w.name + "' in a string, where no rename can follow it")
	default:
		at := base + toks[i].Offset + 1
		w.ranges = append(w.ranges, [2]int{at, at + len(key)})
	}

	return true
}

// argumentMember reads the word toks[i], the name, written after
// `arguments.`, or after `local.`, which is another variable, and reports
// whether it was.
func (w *renameWalk) argumentMember(toks []Token, i int, st *bracketState, base int) bool {
	if i < 2 || toks[i-1].Kind != TokDot {
		return false
	}

	if scopeWordAt(toks, i-2, "local") {
		w.fail("the function also has a local variable '" + w.name + "'")

		return true
	}

	if !scopeWordAt(toks, i-2, "arguments") {
		return false
	}

	if st.fnDepth > 0 || st.inArrow(i) {
		w.fail("a function inside this one uses arguments." + w.name + ", which is that function's own argument")

		return true
	}

	w.ranges = append(w.ranges, [2]int{base + toks[i].Offset, base + toks[i].Offset + len(toks[i].Value)})

	return true
}

// iterators are the functions that call the function they are given with its
// arguments in order, never by name.
var iterators = map[string]bool{
	"each": true, "map": true, "filter": true, "reduce": true, "reduceright": true, "some": true, "every": true, "sort": true, "tosorted": true,
	"arrayeach": true, "arraymap": true, "arrayfilter": true, "arrayreduce": true, "arrayreduceright": true, "arraysome": true,
	"arrayevery": true, "arraysort": true, "arrayfind": true, "arrayfindnocase": true, "arrayfindall": true, "arrayfindallnocase": true,
	"structeach": true, "structmap": true, "structfilter": true, "structreduce": true, "structsome": true, "structevery": true, "structsort": true,
	"queryeach": true, "querymap": true, "queryfilter": true, "queryreduce": true, "querysome": true, "queryevery": true, "querysort": true,
	"listeach": true, "listmap": true, "listfilter": true, "listreduce": true, "listsome": true, "listevery": true,
	"collectioneach": true, "collectionmap": true, "collectionfilter": true, "collectionreduce": true, "then": true,
}

// givenToAnIterator reports whether the closure whose parameters stand at sc in
// content, inside the body that starts at from, is written as an argument of
// one of iterators.
func givenToAnIterator(content string, from int, sc *renameScope) bool {
	toks := scriptTokens(content[from:sc.paramsAt])
	i := len(toks) - 1

	// `function (` before the parameters, or the ( of an arrow function's.
	if i >= 0 && toks[i].Kind == TokLParen {
		i--
		if i >= 0 && toks[i].Kind == TokIdent && strings.EqualFold(toks[i].Value, "function") {
			i--
		} else if i >= 0 && toks[i].Kind == TokIdent {
			i++ // `each( item => … )`: the ( is the call's
		}
	}

	for depth := 0; i >= 0; i-- {
		switch toks[i].Kind {
		case TokRParen, TokRBracket, TokRBrace:
			depth++
		case TokLBracket, TokLBrace:
			depth--
			if depth < 0 {
				return false
			}
		case TokLParen:
			depth--
			if depth < 0 {
				return i > 0 && iterators[strings.ToLower(toks[i-1].Value)]
			}
		case TokEquals, TokSemicolon, TokQuestion:
			if depth == 0 {
				return false
			}
		default:
		}
	}

	return false
}

// planClosureArgument plans the rename of an argument of a closure that only an
// iterator calls.
func planClosureArgument(content string, spans []FunctionSpan, sc *renameScope, name string) (*LocalRename, error) {
	body := content[sc.body:sc.bodyEnd]
	if strings.Contains(body, "```") || lex.IndexFold(body, "<cf") >= 0 {
		return nil, refuse("the function holds CF tags")
	}

	w := &renameWalk{
		name:        name,
		argument:    true,
		nonCallable: argHasNonCallableTypeInParams(sc.params, name),
		taken:       map[string]string{},
		nested:      nestedRanges(spans, sc.body, sc.bodyEnd),
	}
	w.params(sc.params, sc.paramsAt)
	w.walk(body, sc.body, false)

	return w.argumentPlan(content, spans, -1)
}

// CallArgument is a label of a call's argument, `x` of `f( x = 1 )`, and where
// it stands.
type CallArgument struct {
	Name       string
	Start, End int
}

// CallArguments reads the arguments of the call whose name ends at the offset
// at of content: the names they are given by, and whether they also come from
// an argumentCollection, whose keys name them. ok is false when no argument
// list that closes stands there.
func CallArguments(content string, at int) (named []CallArgument, collection, ok bool) {
	if at < 0 || at > len(content) {
		return nil, false, false
	}

	var (
		sc      = NewScriptScanner(content[at:])
		depth   int
		pending Token // the token after a ( or a comma of the call itself
		starts  bool
	)

	for {
		t := sc.NextSkipComments()

		if depth == 0 && t.Kind != TokLParen {
			return nil, false, false
		}

		if depth == 1 && pending.Value != "" && labels(content[at:], t) {
			name, start := pending.Value, at+pending.Offset
			if pending.Kind == TokString {
				name, start = stringContent(name), start+1
			}

			if strings.EqualFold(name, "argumentCollection") {
				collection = true
			} else {
				named = append(named, CallArgument{Name: name, Start: start, End: start + len(name)})
			}
		}

		pending = Token{}

		switch t.Kind {
		case TokEOF:
			return nil, false, false
		case TokLParen, TokLBracket, TokLBrace:
			depth++
			starts = depth == 1

			continue
		case TokRParen, TokRBracket, TokRBrace:
			depth--
			if depth == 0 {
				return named, collection, true
			}
		case TokComma:
			starts = depth == 1

			continue
		case TokIdent, TokString:
			if starts {
				pending = t
			}
		default:
		}

		starts = false
	}
}

// labels reports whether t, after a word of text, makes it a label: a colon or
// an `=`, and not the start of a `==` or of an arrow.
func labels(text string, t Token) bool {
	if t.Kind == TokColon {
		return true
	}

	next := t.Offset + 1

	return t.Kind == TokEquals && (next >= len(text) || text[next] != '=' && text[next] != '>')
}
