package parser

import (
	"iter"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
)

// VarOccurrence is a byte range [Start, End) in a document naming a variable.
type VarOccurrence struct {
	Start int
	End   int
}

// FindVariableOccurrences finds every occurrence of variable name belonging to
// scope in content.
//
// When funcSpan is non-nil (for function-scoped bindings such as local or
// arguments), the search stays within that function. When funcSpan is nil (for
// file/page-scoped bindings such as variables, this, url, etc.), the whole
// document is searched while skipping bare occurrences inside shadowSpans (any
// function that declares a local or argument of the same name).
//
// A call of the name is an occurrence of a local that is given a function, and,
// when called says so, of any other: an argument may be a function, which only
// the caller can tell from a function of the name.
func FindVariableOccurrences(content, name string, scope Scope, funcSpan *FunctionSpan, allSpans, shadowSpans []FunctionSpan, called bool) []VarOccurrence {
	if name == "" || content == "" {
		return nil
	}

	w := &varRefFinder{
		content:     content,
		name:        name,
		scope:       scope,
		shadowSpans: shadowSpans,
		outputSpans: OutputSpans(content),
		called:      called,
	}

	if funcSpan != nil {
		w.nested = nestedRanges(allSpans, funcSpan.Start, funcSpan.End)
		w.walkFunction(funcSpan)
	} else {
		w.walkDocument()
	}

	if len(w.occs) == 0 {
		return nil
	}

	slices.SortFunc(w.occs, func(a, b VarOccurrence) int {
		if a.Start != b.Start {
			return a.Start - b.Start
		}

		return a.End - b.End
	})

	return slices.Compact(w.occs)
}

type varRefFinder struct {
	content     string
	name        string
	scope       Scope
	nested      [][2]int
	shadowSpans []FunctionSpan
	outputSpans [][2]int
	occs        []VarOccurrence
	// rename reads the code instead, for a rename of a variable.
	rename *tagWalk
	// called is set when the variable holds a function, so that a call of its
	// name is a use of it.
	called bool
}

func (f *varRefFinder) walkFunction(fn *FunctionSpan) {
	if fn.Kind != FunctionTag {
		if f.scope == ScopeArguments && fn.Params >= 0 && fn.ParamsEnd > fn.Params {
			for _, p := range parseParams(fn.ParamsText(f.content)) {
				if strings.EqualFold(p.name, f.name) {
					start := fn.Params + p.nameAt
					f.occs = append(f.occs, VarOccurrence{Start: start, End: start + len(p.name)})
				}
			}
		}

		if fn.Body >= 0 && fn.BodyEnd > fn.Body {
			f.walkScript(f.content[fn.Body:fn.BodyEnd], fn.Body, false)
		}

		return
	}

	// Tag function: walk each classified region clipped to [fn.Start, fn.End).
	for _, r := range ClassifyRegions(f.content) {
		rStart := max(r.Offset, fn.Start)
		rEnd := min(r.Offset+len(r.Text), fn.End)

		if rStart >= rEnd {
			continue
		}

		sub := f.content[rStart:rEnd]

		switch r.Kind {
		case RegionScript:
			f.walkScript(sub, rStart, false)
		case RegionTag:
			f.walkTagRegion(sub, rStart)
		case RegionSkip:
			// A <script> block's #...# is evaluated in output as any other text's.
			f.walkOutputText(sub, rStart)
		}
	}
}

func (f *varRefFinder) walkDocument() {
	for _, r := range ClassifyRegions(f.content) {
		switch r.Kind {
		case RegionScript:
			f.walkScript(r.Text, r.Offset, false)
		case RegionTag:
			f.walkTagRegion(r.Text, r.Offset)
		case RegionSkip:
			f.walkOutputText(r.Text, r.Offset)
		}
	}
}

func (f *varRefFinder) acceptsBare() bool {
	switch f.scope {
	case ScopeLocal, ScopeArguments, ScopeVariables:
		return true
	default:
		return false
	}
}

func (f *varRefFinder) matchesPrefix(prefix string) bool {
	sc, ok := ScopeForPrefix(prefix)

	return ok && sc == f.scope
}

func (f *varRefFinder) inNested(off int) bool {
	for _, r := range f.nested {
		if off >= r[0] && off < r[1] {
			return true
		}
	}

	return false
}

func (f *varRefFinder) isShadowedBare(off int) bool {
	for i := range f.shadowSpans {
		sp := &f.shadowSpans[i]
		if off >= sp.Start && off < sp.End {
			return true
		}
	}

	return false
}

func (f *varRefFinder) inOutput(off int) bool {
	for _, span := range f.outputSpans {
		if off < span[0] {
			return false
		}

		if off < span[1] {
			return true
		}
	}

	return false
}

func (f *varRefFinder) walkScript(text string, base int, expr bool) {
	if f.rename != nil {
		f.rename.code(text, base, expr)

		return
	}

	toks := scriptTokens(text)
	st := bracketState{types: map[int]bool{}, expr: expr}

	if !expr && f.scope == ScopeLocal && !f.called {
		f.called = holdsFunction(toks, f.name)
	}

	markArrowParams(toks, &st)

	// Collect closures/arrows that shadow f.name via their own params or var decls,
	// and all closure/arrow bodies so script-syntax tags respect closure scoping.
	var (
		shadowedClosures [][2]int
		closureBodies    [][2]int
	)

	for i, t := range toks {
		if f.inNested(base + t.Offset) {
			continue
		}

		switch t.Kind {
		case TokLParen, TokLBracket, TokLBrace:
			st.open(toks, i, expr)
		case TokRParen, TokRBracket, TokRBrace:
			st.shut(t.Kind)
		case TokQuestion:
			if top := st.top(); top != nil {
				top.ternary++
			}
		case TokColon:
			if top := st.top(); top != nil && top.ternary > 0 {
				top.ternary--
			}
		case TokComma:
			if top := st.top(); top != nil {
				top.inDefault = false
			}
		case TokEquals:
			if isArrow(toks, i) {
				from, end := i+1, arrowBodyEnd(toks, i)

				if i+2 < len(toks) && toks[i+2].Kind == TokLBrace {
					from = i + 2

					if end = matching(toks, i+2, TokLBrace, TokRBrace); end < 0 {
						end = len(toks)
					}

					st.arrows = append(st.arrows, [2]int{from, end})
				}

				closureBodies = append(closureBodies, [2]int{from, end})

				if arrowShadowsName(toks, i, end, f.name) {
					shadowedClosures = append(shadowedClosures, [2]int{from, end})
				}
			}

			if top := st.top(); top != nil && top.kind == rnParams && !equalsPair(toks, i) {
				top.inDefault = true
			}
		case TokString:
			f.walkString(text, t, base, shadowedClosures, i)

			if lex.IndexFold(t.Value, f.name) >= 0 && !inTokenSpans(shadowedClosures, i) && usedBySQL(text, toks, i) == sqlRenames {
				f.queryTables(t.Value, base+t.Offset)
			}
		case TokIdent:
			f.walkScriptWord(toks, i, &st, base, &shadowedClosures, &closureBodies)
		default:
		}
	}

	if !expr {
		f.matchScriptTags(text, toks, base, shadowedClosures, closureBodies)
	}
}

func (f *varRefFinder) walkScriptWord(toks []Token, i int, st *bracketState, base int, shadowedClosures, closureBodies *[][2]int) {
	t := toks[i]
	lower := strings.ToLower(t.Value)

	var prev, next Token
	if i > 0 {
		prev = toks[i-1]
	}

	if i+1 < len(toks) {
		next = toks[i+1]
	}

	switch lower {
	case "function":
		if prev.Kind != TokDot {
			st.pendFunc = true

			if body, ok := closureBodySpan(toks, i); ok {
				*closureBodies = append(*closureBodies, body)
			}

			if span, ok := closureShadowSpan(toks, i, f.name); ok {
				*shadowedClosures = append(*shadowedClosures, span)
			}
		}
	case "var":
		if prev.Kind != TokDot {
			markVarTypes(toks, i, st)
		}
	case "catch":
		markCatchTypes(toks, i, st)
	}

	if st.types[i] || !strings.EqualFold(t.Value, f.name) {
		return
	}

	// Skip nested function names (`function foo(`) and closure parameter names.
	if prev.Kind == TokIdent && strings.EqualFold(prev.Value, "function") && next.Kind == TokLParen {
		return
	}

	if top := st.top(); top != nil && top.kind == rnParams && !top.inDefault {
		return
	}

	if prev.Kind == TokDot && !rest(toks, i) {
		if i >= 2 && toks[i-2].Kind == TokIdent && (i < 3 || toks[i-3].Kind != TokDot) && f.matchesPrefix(toks[i-2].Value) {
			// Inside a closure or arrow function, `local.x` belongs to the closure.
			if f.scope == ScopeLocal && (st.fnDepth > 0 || st.inArrow(i)) {
				return
			}

			f.occs = append(f.occs, VarOccurrence{Start: base + t.Offset, End: base + t.Offset + len(t.Value)})
		}

		return
	}

	if !f.acceptsBare() || inTokenSpans(*shadowedClosures, i) || f.isShadowedBare(base+t.Offset) {
		return
	}

	// A call `name(` is a function's, unless the variable holds one.
	if next.Kind == TokLParen && !f.called && !declaresOrCreates(prev) {
		return
	}

	if classifyWord(toks, i, st) == wordOther {
		return
	}

	f.occs = append(f.occs, VarOccurrence{Start: base + t.Offset, End: base + t.Offset + len(t.Value)})
}

func (f *varRefFinder) walkString(text string, t Token, base int, shadowed [][2]int, tokIdx int) {
	if len(t.Value) < 2 || inTokenSpans(shadowed, tokIdx) {
		return
	}

	inner := stringContent(t.Value)

	if IsLoopCondition(text, t.Offset) {
		f.walkScript(inner, base+t.Offset+1, true)

		return
	}

	for _, seg := range hashSegments(inner) {
		f.walkScript(inner[seg[0]:seg[1]], base+t.Offset+1+seg[0], true)
	}
}

func markVarTypes(toks []Token, i int, st *bracketState) {
	last := -1

	for j := i + 1; j < len(toks); j++ {
		t := toks[j]
		if t.Kind == TokDot {
			continue
		}

		if t.Kind != TokIdent || strings.EqualFold(t.Value, "in") {
			break
		}

		if last >= 0 && t.Line != toks[last].Line {
			break
		}

		last = j
	}

	if last >= 0 {
		last = declaredWord(toks, i, last)
	}

	for j := i + 1; j < last; j++ {
		st.types[j] = true
	}
}

func markCatchTypes(toks []Token, i int, st *bracketState) {
	last := -1

	for j := i + 1; j < len(toks) && toks[j].Kind != TokRParen; j++ {
		if toks[j].Kind == TokIdent {
			last = j
		}
	}

	for j := i + 1; j < last; j++ {
		st.types[j] = true
	}
}

func inTokenSpans(spans [][2]int, idx int) bool {
	for _, sp := range spans {
		if idx > sp[0] && idx < sp[1] {
			return true
		}
	}

	return false
}

func closureShadowSpan(toks []Token, fnIdx int, name string) ([2]int, bool) {
	if fnIdx+1 >= len(toks) || toks[fnIdx+1].Kind != TokLParen {
		return [2]int{}, false
	}

	rparen := matching(toks, fnIdx+1, TokLParen, TokRParen)
	if rparen < 0 {
		return [2]int{}, false
	}

	open := rparen + 1
	for open < len(toks) && toks[open].Kind != TokLBrace && toks[open].Kind != TokSemicolon && toks[open].Kind != TokRParen {
		open++
	}

	if open >= len(toks) || toks[open].Kind != TokLBrace {
		return [2]int{}, false
	}

	end := matching(toks, open, TokLBrace, TokRBrace)
	if end < 0 {
		return [2]int{}, false
	}

	if paramNamed(toks, fnIdx+2, rparen, name) || bodyDeclaresVar(toks, open+1, end, name) {
		return [2]int{open, end}, true
	}

	return [2]int{}, false
}

func arrowShadowsName(toks []Token, arrowIdx, bodyEnd int, name string) bool {
	if arrowIdx > 0 {
		lo := arrowIdx - 1
		if toks[lo].Kind == TokRParen {
			if open := matchingBack(toks, lo); open >= 0 {
				lo = open
			}
		}

		if toks[lo].Kind == TokLParen {
			lo++
		}

		if paramNamed(toks, lo, arrowIdx, name) {
			return true
		}
	}

	return bodyDeclaresVar(toks, arrowIdx+3, bodyEnd, name)
}

// paramNamed reports whether the parameters toks[from:to] have one called name.
// The words of a default value, `a = count( b )`, are none.
func paramNamed(toks []Token, from, to int, name string) bool {
	for i := range paramTokens(toks, from, to) {
		if strings.EqualFold(toks[i].Value, name) {
			return true
		}
	}

	return false
}

// markArrowParams marks the parameters of the arrow functions of toks, which
// are names of their own: their `=>` comes after them.
func markArrowParams(toks []Token, st *bracketState) {
	for i := range toks {
		if i == 0 || !isArrow(toks, i) {
			continue
		}

		from := i - 1
		if toks[from].Kind == TokRParen {
			if from = matchingBack(toks, from); from < 0 {
				continue
			}

			from++
		}

		for j := range paramTokens(toks, from, i) {
			st.types[j] = true
		}
	}
}

// paramTokens are the words of the parameters toks[from:to] outside their
// default values: the names, and the types before them.
func paramTokens(toks []Token, from, to int) iter.Seq[int] {
	return func(yield func(int) bool) {
		eachParamToken(toks, from, to, yield)
	}
}

func eachParamToken(toks []Token, from, to int, yield func(int) bool) {
	depth, inDefault := 0, false

	for i := from; i < to; i++ {
		switch toks[i].Kind {
		case TokLParen, TokLBracket, TokLBrace:
			depth++
		case TokRParen, TokRBracket, TokRBrace:
			depth--
		case TokEquals:
			inDefault = true
		case TokComma:
			if depth == 0 {
				inDefault = false
			}
		case TokIdent:
			if depth == 0 && !inDefault && !yield(i) {
				return
			}
		default:
		}
	}
}

// bodyDeclaresVar reports whether toks[from:to], a function's body, declares
// name for itself, with `var` or as `local.name = …`. What a function inside it
// declares is that function's own.
func bodyDeclaresVar(toks []Token, from, to int, name string) bool {
	for declared := range declaredIn(toks, from, to) {
		if strings.EqualFold(declared, name) {
			return true
		}
	}

	return false
}

// declaredIn are the names bodyDeclaresVar finds declared.
func declaredIn(toks []Token, from, to int) iter.Seq[string] {
	return func(yield func(string) bool) { eachDeclaredIn(toks, from, to, yield) }
}

func eachDeclaredIn(toks []Token, from, to int, yield func(string) bool) {
	for j := from; j+1 < to; j++ {
		if end := functionBodyEnd(toks, j); end > j {
			j = end

			continue
		}

		if toks[j].Kind != TokIdent || j > 0 && toks[j-1].Kind == TokDot {
			continue
		}

		switch strings.ToLower(toks[j].Value) {
		case "var":
			if at := varNameAt(toks, j, to); at >= 0 && !yield(toks[at].Value) {
				return
			}
		case "local":
			if j+3 < to && toks[j+1].Kind == TokDot && toks[j+3].Kind == TokEquals && !equalsPair(toks, j+3) && !yield(toks[j+2].Value) {
				return
			}
		}
	}
}

// varNameAt is the token of the name the `var` at toks[at] declares, or -1.
func varNameAt(toks []Token, at, to int) int {
	last := -1

	for k := at + 1; k < to; k++ {
		if toks[k].Kind == TokDot {
			continue
		}

		if toks[k].Kind != TokIdent || strings.EqualFold(toks[k].Value, "in") || last >= 0 && toks[k].Line != toks[last].Line {
			break
		}

		last = k
	}

	if last < 0 {
		return -1
	}

	return declaredWord(toks, at, last)
}

// functionBodyEnd is the token of the brace that ends the body of the function
// that begins at toks[i], with `function` or with the `=>` of an arrow whose
// body is in braces, or -1 when none does.
func functionBodyEnd(toks []Token, i int) int {
	open := -1

	switch {
	case toks[i].Kind == TokIdent && strings.EqualFold(toks[i].Value, "function") && (i == 0 || toks[i-1].Kind != TokDot):
		params := i + 1
		if params < len(toks) && toks[params].Kind == TokIdent {
			params++
		}

		if params >= len(toks) || toks[params].Kind != TokLParen {
			return -1
		}

		if shut := matching(toks, params, TokLParen, TokRParen); shut >= 0 {
			open = shut + 1

			// `function( item ) localmode=true { ... }`
			for open < len(toks) && toks[open].Kind != TokLBrace && toks[open].Kind != TokSemicolon && toks[open].Kind != TokRParen {
				open++
			}
		}
	case isArrow(toks, i):
		open = i + 2
	}

	if open < 0 || open >= len(toks) || toks[open].Kind != TokLBrace {
		return -1
	}

	return matching(toks, open, TokLBrace, TokRBrace)
}

// isArrow reports whether toks[i] is the `=` of an arrow function's `=>`.
func isArrow(toks []Token, i int) bool {
	return toks[i].Kind == TokEquals && i+1 < len(toks) && toks[i+1].Kind == TokGT && toks[i+1].Offset == toks[i].Offset+1
}

// arrowBodyEnd is the token after the body of the arrow function whose `=>`
// begins at toks[i], a body that is an expression without braces: it ends at a
// comma, a semicolon or a bracket that closes what the arrow stands in.
func arrowBodyEnd(toks []Token, i int) int {
	depth := 0

	for j := i + 2; j < len(toks); j++ {
		switch toks[j].Kind {
		case TokLParen, TokLBracket, TokLBrace:
			depth++
		case TokRParen, TokRBracket, TokRBrace:
			if depth == 0 {
				return j
			}

			depth--
		case TokComma, TokSemicolon:
			if depth == 0 {
				return j
			}
		default:
		}
	}

	return len(toks)
}

// ClosureDeclaring is the innermost callback written in owner, a script
// function, that holds the byte offset at and declares name for itself:
// as a parameter, for which argument is true, or as a variable. ok is false
// when none does, and the name is owner's.
func ClosureDeclaring(content string, owner *FunctionSpan, at int, name string) (span FunctionSpan, argument, ok bool) {
	if owner.Kind == FunctionTag || owner.Body < 0 || at < owner.Body || at > owner.BodyEnd {
		return FunctionSpan{}, false, false
	}

	for _, sc := range closuresAround(content, owner, at) {
		toks := scriptTokens(content[sc.body:sc.bodyEnd])

		argument = slices.Contains(paramNames(sc.params), strings.ToLower(name))
		if !argument && !bodyDeclaresVar(toks, 0, len(toks), name) {
			continue
		}

		return FunctionSpan{
			Kind: owner.Kind, Start: sc.paramsAt, End: sc.bodyEnd,
			Params: sc.paramsAt, ParamsEnd: sc.paramsEnd, Body: sc.body, BodyEnd: sc.bodyEnd,
		}, argument, true
	}

	return FunctionSpan{}, false, false
}

// holdsFunction reports whether name is given a function in toks,
// `name = function(` or `name = ( a ) =>`, so that a call of it is a use of the
// variable.
func holdsFunction(toks []Token, name string) bool {
	for i := 0; i+2 < len(toks); i++ {
		if toks[i].Kind != TokIdent || !strings.EqualFold(toks[i].Value, name) || toks[i+1].Kind != TokEquals || equalsPair(toks, i+1) {
			continue
		}

		value := i + 2

		if toks[value].Kind == TokIdent {
			if strings.EqualFold(toks[value].Value, "function") || value+1 < len(toks) && isArrow(toks, value+1) {
				return true
			}
		}

		if toks[value].Kind == TokLParen {
			if shut := matching(toks, value, TokLParen, TokRParen); shut >= 0 && shut+1 < len(toks) && isArrow(toks, shut+1) {
				return true
			}
		}
	}

	return false
}

func (f *varRefFinder) walkTagRegion(text string, base int) {
	ends := newTagEnds(text)

	for pos := 0; pos < len(text); {
		tagStart := f.nextTag(text, pos, base)
		if tagStart > pos {
			f.walkOutputText(text[pos:tagStart], base+pos)
		}

		if tagStart >= len(text) {
			break
		}

		if strings.HasPrefix(text[tagStart:], "<!---") {
			pos = SkipCFMLComment(text, tagStart)

			continue
		}

		endRel := ends.at(tagStart)
		if endRel < 0 {
			if f.rename != nil {
				f.rename.fail("the function holds a tag that does not end")
			}

			pos = tagStart + 1

			continue
		}

		tagEnd := tagStart + endRel + 1

		// The CFML tags inside a tag of the markup, `<li <cfif open>class="x"</cfif>>`,
		// are read as tags of their own.
		if !lex.HasPrefixFold(text[tagStart+1:], "cf") {
			if inner := nestedTag(text[tagStart+1 : tagEnd]); inner >= 0 {
				tagEnd = tagStart + 1 + inner
				f.walkOutputText(text[tagStart:tagEnd], base+tagStart)
				pos = tagEnd

				continue
			}
		}

		tag := text[tagStart:tagEnd]
		f.walkTag(tag, base+tagStart)

		if strings.EqualFold(extractIdent(tag[1:]), "cfquery") {
			if shut := lex.IndexFold(text[tagEnd:], "</cfquery"); shut >= 0 {
				f.walkQuery(tag, text[tagEnd:tagEnd+shut], base+tagEnd)
			}
		}

		pos = tagEnd
	}
}

// walkQuery reads the SQL of a <cfquery>, whose tag is given.
func (f *varRefFinder) walkQuery(tag, sql string, base int) {
	switch {
	case f.rename != nil:
		f.rename.query(tag, sql, base)
	case lex.IndexFold(sql, f.name) >= 0 && QueriesQueries(tag):
		f.queryTables(`"`+sql, base-1)
	}
}

// queryTables finds the variable in the SQL of a query of queries, which reads
// its tables from variables: `select * from rows`. sql begins with a quote.
func (f *varRefFinder) queryTables(sql string, base int) {
	if !f.acceptsBare() || f.isShadowedBare(base) || f.inNested(base) {
		return
	}

	ranges, _ := tablesNamed(sql, f.name)
	for _, r := range ranges {
		f.occs = append(f.occs, VarOccurrence{Start: base + r[0], End: base + r[1]})
	}
}

// nextTag is where the next tag of text starts, from pos, or len(text). A `<`
// that no name follows is not one (`a < b` in a query), nor is one inside an
// expression the output evaluates, `#replace( x, "<br>", "" )#`.
func (f *varRefFinder) nextTag(text string, pos, base int) int {
	for i := pos; i < len(text); {
		rel := strings.IndexAny(text[i:], "<#")
		if rel < 0 {
			return len(text)
		}

		i += rel

		if text[i] == '<' {
			if opensTag(text[i+1:]) {
				return i
			}

			i++

			continue
		}

		if !f.inOutput(base + i) {
			i++

			continue
		}

		if i+1 < len(text) && text[i+1] == '#' {
			i += 2

			continue
		}

		end := hashEnd(text, i)
		if end < 0 {
			i++

			continue
		}

		i = end + 1
	}

	return len(text)
}

// opensTag reports whether rest, what follows a `<`, makes it a tag's or a CFML
// comment's: a name does, and `<![CDATA[` and an HTML comment are text, whose
// expressions the output evaluates.
func opensTag(rest string) bool {
	if strings.HasPrefix(rest, "!---") {
		return true
	}

	rest = strings.TrimPrefix(rest, "/")

	return rest != "" && lex.IsIdent(rest[0])
}

// nestedTag is where the first CFML tag inside s, a tag of the markup, starts,
// or -1.
func nestedTag(s string) int {
	open, shut := lex.IndexFold(s, "<cf"), lex.IndexFold(s, "</cf")
	comment := strings.Index(s, "<!---")
	first := -1

	for _, at := range [...]int{open, shut, comment} {
		if at >= 0 && (first < 0 || at < first) {
			first = at
		}
	}

	return first
}

func (f *varRefFinder) walkOutputText(text string, base int) {
	if !strings.ContainsRune(text, '#') {
		return
	}

	for _, seg := range hashSegments(text) {
		if f.inOutput(base + seg[0]) {
			f.walkScript(text[seg[0]:seg[1]], base+seg[0], true)
		}
	}
}

func (f *varRefFinder) walkTag(tag string, base int) {
	if len(tag) < 3 || tag[1] == '/' || tag[1] == '!' {
		return
	}

	name := extractIdent(tag[1:])
	if name == "" {
		return
	}

	lower := strings.ToLower(name)

	if f.rename != nil {
		f.rename.tag(tagWord(tag), tag)
	}

	if !strings.HasPrefix(lower, "cf") {
		if f.inOutput(base) {
			f.walkOutputText(tag, base)
		}

		return
	}

	switch lower {
	case "cfset", "cfif", "cfelseif", "cfreturn":
		bodyStart := 1 + len(name)
		bodyEnd := len(tag) - 1

		if bodyEnd > bodyStart && tag[bodyEnd-1] == '/' {
			bodyEnd--
		}

		if bodyEnd > bodyStart {
			f.walkScript(tag[bodyStart:bodyEnd], base+bodyStart, lower != "cfset")
		}

		return
	}

	f.walkTagAttrs(lower, tag, base)
}

func (f *varRefFinder) walkTagAttrs(tagLower, tag string, base int) {
	sc := newAttrScanner(tag, cfAttrs)

	for {
		a, ok := sc.next()
		if !ok {
			break
		}

		if a.valStart < 0 || a.valEnd < a.valStart {
			continue
		}

		attrName := strings.ToLower(tag[a.nameStart:a.nameEnd])
		valStart := base + a.valStart
		valText := tag[a.valStart:a.valEnd]

		binds := isVarBindingAttr(tagLower, attrName, f.scope)

		switch {
		case f.rename == nil:
		case strings.ContainsRune(valText, '#'):
			// Read below, as code.
		case binds || attrName == "query":
			f.rename.binding(tagLower, valText, valStart)

			continue
		case attrName != "condition":
			f.rename.attribute(tagLower, attrName, valText)
		}

		if binds && f.rename == nil {
			f.matchAttrBinding(valText, valStart, false, false)
		}

		// The one attribute that is an expression, hashes or none.
		if attrName == "condition" && (tagLower == "cfloop" || tagLower == "cfwhile") {
			f.walkScript(valText, valStart, true)

			continue
		}

		if strings.ContainsRune(valText, '#') {
			for _, seg := range hashSegments(valText) {
				f.walkScript(valText[seg[0]:seg[1]], valStart+seg[0], true)
			}
		}
	}
}

// tagWord is the name of tag, its library's prefix included, in lowercase.
func tagWord(tag string) string {
	end := 1
	for end < len(tag) && (lex.IsWord(tag[end]) || tag[end] == ':' || tag[end] == '-') {
		end++
	}

	return strings.ToLower(tag[1:end])
}

// isVarBindingAttr reports whether an attribute names a variable, one the tag
// sets or, as `query` does in a loop, one it reads.
func isVarBindingAttr(tagLower, attrLower string, scope Scope) bool {
	switch tagLower {
	case "cfargument":
		return attrLower == "name" && scope == ScopeArguments
	case "cfparam":
		return attrLower == "name"
	case "cfoutput", "cfmail", "cfchartseries", "cfgrid", "cftable":
		return attrLower == "query"
	case "cfloop":
		return attrLower == "query" || slices.Contains(TagOutputs(tagLower), attrLower)
	default:
		return slices.Contains(TagOutputs(tagLower), attrLower)
	}
}

// closureBodySpan returns the token-index span [open, close] of a closure's
// brace body starting at the `function` token at fnIdx.
func closureBodySpan(toks []Token, fnIdx int) ([2]int, bool) {
	params := fnIdx + 1
	if params < len(toks) && toks[params].Kind == TokIdent {
		params++
	}

	if params >= len(toks) || toks[params].Kind != TokLParen {
		return [2]int{}, false
	}

	rparen := matching(toks, params, TokLParen, TokRParen)
	if rparen < 0 {
		return [2]int{}, false
	}

	open := rparen + 1
	for open < len(toks) && toks[open].Kind != TokLBrace && toks[open].Kind != TokSemicolon && toks[open].Kind != TokRParen {
		open++
	}

	if open >= len(toks) || toks[open].Kind != TokLBrace {
		return [2]int{}, false
	}

	closeBrace := matching(toks, open, TokLBrace, TokRBrace)
	if closeBrace < 0 {
		closeBrace = len(toks)
	}

	return [2]int{open, closeBrace}, true
}

// matchScriptTags matches the variables that the tags written in script name,
// `query name="rs" {` or `cfhttp( url = "a", result = "local.r" )`. toks are
// text's tokens, and text stands at base in the page.
func (f *varRefFinder) matchScriptTags(text string, toks []Token, base int, shadowedClosures, closureBodies [][2]int) {
	w := assignmentWalk{src: text, lines: LineTable{0}, toks: toks}

	list := w.walk(nil)
	for i := range list {
		a := &list[i]
		if a.Op != AssignAttribute || !a.HasLiteral || f.inNested(base+a.At) {
			continue
		}

		tag := a.Tag
		if !strings.HasPrefix(tag, "cf") {
			tag = "cf" + tag
		}

		if isVarBindingAttr(tag, a.Target, f.scope) {
			tokIdx, _ := slices.BinarySearchFunc(toks, a.At, func(t Token, off int) int {
				return t.Offset - off
			})
			shadowed := inTokenSpans(shadowedClosures, tokIdx)
			inClosure := inTokenSpans(closureBodies, tokIdx)

			f.matchAttrBinding(a.Literal, base+a.Value[0]+1, shadowed, inClosure)
		}
	}
}

// matchAttrBinding matches the variable an attribute names: `rs`, `local.rs`,
// or `result` in `result.body`.
func (f *varRefFinder) matchAttrBinding(val string, valStart int, shadowed, inClosure bool) {
	for i := range len(val) {
		if c := val[i]; !lex.IsIdent(c) && c != '.' && c != '[' && c != ']' && c != ' ' && c != '\t' {
			return
		}
	}

	trimmed := strings.TrimSpace(val)
	if strings.ContainsAny(trimmed, " \t") {
		return
	}

	head, _, dotted := strings.Cut(trimmed, ".")
	scope, isScoped := ScopeForPrefix(head)

	if inClosure && f.scope == ScopeLocal && isScoped && dotted && scope == ScopeLocal {
		return
	}

	if shadowed && (!isScoped || !dotted) {
		return
	}

	f.walkScript(val, valStart, true)
}
