package lint

import (
	"fmt"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/parser"
)

func init() {
	registerUnusedRules(DefaultRegistry)
}

func registerUnusedRules(reg *Registry) {
	reg.Register(Rule{
		Code:            "UNUSED_LOCAL_VARIABLE",
		DefaultSeverity: "INFO",
		Check:           checkUnusedLocalVariable,
	})
	reg.Register(Rule{
		Code:            "UNUSED_METHOD_ARGUMENT",
		DefaultSeverity: "INFO",
		Check:           checkUnusedMethodArgument,
	})
}

type localDecl struct {
	name   string
	offset int
}

type unusedFuncAnalysis struct {
	// queriesQueries is set in a function that runs a query of queries.
	queriesQueries bool

	funcName  string
	params    []localDecl
	locals    []localDecl
	localSeen scopedNames
	used      scopedNames
	// at is where what is being read stands in the file.
	at          int
	usesAllArgs bool
	// usesAllLocals is set where the local scope is read as a whole:
	// `return local`, `foo(argumentCollection=local)`, `local[key]`.
	usesAllLocals bool

	paramNames map[string]bool
	tokens     *tokenCache // nil reads each text itself
}

func checkUnusedLocalVariable(fc *FileContext) []report.Issue {
	var out []report.Issue

	for _, a := range fc.unusedAnalyses() {
		if a.usesAllLocals {
			continue
		}

		for _, d := range a.locals {
			low := strings.ToLower(d.name)
			if low == "local" || a.used.usedIn(low, d.offset) {
				continue
			}

			out = append(out, issueInFunc(fc, d.offset, fmt.Sprintf("Local variable %s is not used in function %s. Consider removing it.", d.name, a.funcName), d.name, a.funcName))
		}
	}

	return out
}

func checkUnusedMethodArgument(fc *FileContext) []report.Issue {
	var out []report.Issue

	for _, a := range fc.unusedAnalyses() {
		if a.usesAllArgs {
			continue
		}

		for _, p := range a.params {
			low := strings.ToLower(p.name)
			if a.used.anywhere(low) {
				continue
			}

			out = append(out, issueInFunc(fc, p.offset, fmt.Sprintf("Argument %s is not used in function %s. Consider removing it.", p.name, a.funcName), p.name, a.funcName))
		}
	}

	return out
}

func analyzeFuncUnused(tokens *tokenCache, src string, sp *parser.FunctionSpan, closures *closureTree) *unusedFuncAnalysis {
	a := &unusedFuncAnalysis{
		tokens:     tokens,
		funcName:   sp.Name,
		localSeen:  newScopedNames(closures),
		used:       newScopedNames(closures),
		paramNames: map[string]bool{},
	}

	body := sp.BodyText(src)

	// 1. Collect script parameters or <cfargument> tags.
	if sp.Params >= 0 {
		if pText := sp.ParamsText(src); pText != "" {
			collectUnusedScriptParams(pText, sp.Params, a)
		}
	} else {
		for _, tag := range parser.CFTags(body, "cfargument") {
			if tag.Close {
				continue
			}

			if name, ok := tag.Attr("name"); ok {
				trimmed := strings.TrimSpace(name)
				if trimmed != "" {
					a.params = append(a.params, localDecl{name: trimmed, offset: sp.Body + tag.Start})
					a.paramNames[strings.ToLower(trimmed)] = true
				}
			}
		}
	}

	if body == "" {
		return a
	}

	code := codeOf(sp, body, sp.Body)

	if a.queriesQueries = parser.QueriesQueries(body); a.queriesQueries {
		useQueriedInTags(body, code.tags, sp.Body, a)

		for _, r := range code.regions {
			if r.Kind == parser.RegionScript {
				from := r.Offset - sp.Body
				for _, q := range parser.ScriptQueries(body[from : from+len(r.Text)]) {
					a.at = r.Offset + q.Start
					useQueried(body[from+q.Start:from+q.End], a)
				}
			}
		}
	}

	// 2. Collect tag attributes that reference or bind local/arg names.
	scanTagsForUnused(code.tags, sp.Body, a)

	// 3. Scan the script, the markup and the expression tags.
	for _, r := range code.regions {
		if r.Kind == parser.RegionScript {
			scanScriptForUnused(r.Text, r.Offset, a)
		} else {
			forEachMarkupPart(r.Text, func(part string, off int) {
				a.at = r.Offset + off
				scanHashInterpolationsForUnused(part, a)
			})
		}
	}

	for _, tag := range parser.CFTags(code.tags, "cfset", "cfif", "cfelseif", "cfreturn") {
		if tag.Close {
			continue
		}

		txt := tag.Text()
		if len(txt) <= len(tag.Name)+2 {
			continue
		}

		innerStart := len(tag.Name) + 1
		scanScriptForUnused(txt[innerStart:len(txt)-1], sp.Body+tag.Start+innerStart, a)
	}

	forEachLoopCondition(parser.CFTags(code.tags, "cfloop", "cfwhile"), func(cond string, at int) {
		scanScriptForUnused(cond, sp.Body+at, a)
	})

	return a
}

// forEachLoopCondition gives fn the condition of each <cfloop condition="..."> or
// <cfwhile condition="..."> in tags, with where its tag starts: an expression
// written without #...#.
func forEachLoopCondition(tags []parser.CFTag, fn func(cond string, at int)) {
	for i := range tags {
		if cond, ok := tags[i].Attr("condition"); ok && !tags[i].Close {
			fn(cond, tags[i].Start)
		}
	}
}

// evaluatesString are the functions that read a string as an expression.
var evaluatesString = map[string]bool{
	"isdefined": true, "evaluate": true, "precisionevaluate": true, "iif": true, "de": true,
}

// namesBeforeColon reports whether a name followed by a colon is a key or a
// named argument (`{a: 1}`, `f(a: 1)`), going by the token before it, rather
// than a value read there (`ok ? a : 0`, `case a:`).
func namesBeforeColon(prev parser.TokenKind) bool {
	switch prev {
	case parser.TokLBrace, parser.TokLBracket, parser.TokLParen, parser.TokComma, parser.TokEOF:
		return true
	default:
		return false
	}
}

func collectUnusedScriptParams(paramsText string, baseOffset int, a *unusedFuncAnalysis) {
	sc := parser.NewSourceScanner(paramsText)

	var (
		toks  []parser.Token
		depth = 0
	)

	flush := func() {
		if len(toks) == 0 {
			return
		}

		var nameTok parser.Token

		for _, t := range toks {
			if t.Kind == parser.TokEquals {
				break
			}

			if t.Kind == parser.TokIdent {
				nameTok = t
			}
		}

		if nameTok.Kind == parser.TokIdent {
			a.params = append(a.params, localDecl{name: nameTok.Value, offset: baseOffset + nameTok.Offset})
			a.paramNames[strings.ToLower(nameTok.Value)] = true
		}

		toks = toks[:0]
	}

	for {
		tok := sc.NextSkipComments()
		if tok.Kind == parser.TokEOF {
			flush()

			break
		}

		switch tok.Kind {
		case parser.TokLParen, parser.TokLBracket, parser.TokLBrace:
			depth++
		case parser.TokRParen, parser.TokRBracket, parser.TokRBrace:
			if depth > 0 {
				depth--
			}
		case parser.TokComma:
			if depth == 0 {
				flush()

				continue
			}
		default:
		}

		toks = append(toks, tok)
	}
}

func (a *unusedFuncAnalysis) addLocal(name string, offset int) {
	low := strings.ToLower(name)
	if low == "" || low == "local" || strings.Contains(low, "#") || a.localSeen.declaredAt(low, offset) {
		return // a name with #...# in it is only known when it runs
	}

	a.localSeen.declare(low, offset)
	a.locals = append(a.locals, localDecl{name: name, offset: offset})
}

// use records a read of low, a lowercased name, where the scan stands.
func (a *unusedFuncAnalysis) use(low string) {
	a.used.use(low, a.at)
}

func scanTagsForUnused(body string, baseOffset int, a *unusedFuncAnalysis) {
	// Tag output attributes (e.g. `<cfloop index="iIdx">`, `<cfquery name="qWork">`):
	// mark matching pre-declared var as used; if `local.foo`, record as local decl.
	for _, tag := range parser.CFTags(body, outputBindingTagNames...) {
		if tag.Close {
			continue
		}

		a.at = baseOffset + tag.Start

		attrs := scriptTagOutputAttrs[strings.ToLower(tag.Name)]
		for attr := range attrs {
			val, ok := tag.Attr(attr)
			if !ok {
				continue
			}

			recordUnusedOutputVar(val, baseOffset+tag.Start, a)
		}
	}
}

// recordUnusedOutputVar records a tag/script-tag output attribute value (e.g.
// `local.res`, `local.out.html`, `out.html`, `res`) in unused-variable analysis:
// `local.x` declares local `x`, `local.x.y` and `x.y` mark `x` as used, and
// bare `x` marks `x` as used.
func recordUnusedOutputVar(val string, offset int, a *unusedFuncAnalysis) {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" || strings.Contains(trimmed, "#") {
		return
	}

	if prefix, after, found := strings.Cut(trimmed, "."); found {
		if strings.EqualFold(prefix, "local") && after != "" {
			if root, _, hasDot := strings.Cut(after, "."); hasDot {
				if root != "" {
					a.use(strings.ToLower(root))
				}
			} else {
				a.addLocal(after, offset)
			}
		} else if prefix != "" {
			a.use(strings.ToLower(prefix))
		}

		return
	}

	a.use(strings.ToLower(trimmed))
}

// useQueriedInTags is useQueried for the SQL of each <cfquery> in tags, body
// with what holds no tag blanked.
func useQueriedInTags(body, tags string, baseOffset int, a *unusedFuncAnalysis) {
	from := -1

	for _, tag := range parser.CFTags(tags, "cfquery") {
		if !tag.Close {
			from = tag.End
		} else if from >= 0 {
			a.at = baseOffset + from
			useQueried(body[from:tag.Start], a)

			from = -1
		}
	}
}

// useQueried marks as used the names sql reads from, after a FROM or a JOIN: in
// a query of queries they are variables (`select a from rows, other`).
func useQueried(sql string, a *unusedFuncAnalysis) {
	tables := false

	for i := 0; i < len(sql); {
		if !lex.IsWord(sql[i]) {
			i++

			continue
		}

		start := i
		for i < len(sql) && lex.IsWord(sql[i]) {
			i++
		}

		switch low := strings.ToLower(sql[start:i]); low {
		case "from", "join":
			tables = true
		case "select", "where", "on", "group", "order", "having", "union":
			tables = false
		default:
			if tables {
				a.use(low)
			}
		}
	}
}

func scanScriptForUnused(text string, baseOffset int, a *unusedFuncAnalysis) {
	toks := a.tokens.of(text)

	scanTokensForUnused(toks, baseOffset, a)

	for i := range toks {
		if toks[i].Kind == parser.TokString && parser.IsLoopCondition(text, toks[i].Offset) {
			scanScriptForUnused(unquoteCFMLString(toks[i].Value), baseOffset+toks[i].Offset+1, a)
		}
	}
}

// scanTokensForUnused records the locals toks declare and the variables they
// read.
func scanTokensForUnused(toks []parser.Token, baseOffset int, a *unusedFuncAnalysis) {
	for i := 0; i < len(toks); i++ {
		tok := toks[i]
		a.at = baseOffset + tok.Offset

		// Scan `#...#` interpolations inside string literals.
		if tok.Kind == parser.TokString {
			if a.queriesQueries {
				useQueried(tok.Value, a)
			}

			scanHashInterpolationsForUnused(unquoteCFMLString(tok.Value), a)

			continue
		}

		if tok.Kind != parser.TokIdent {
			continue
		}

		low := strings.ToLower(tok.Value)

		prevKind := parser.TokEOF
		if i > 0 {
			prevKind = toks[i-1].Kind
		}

		// 1. `var name` or `var { a, b } = ...` / `var [ a, b ] = ...` declaration
		if low == "var" && prevKind != parser.TokDot && i+1 < len(toks) {
			if toks[i+1].Kind == parser.TokIdent {
				nameTok := toks[i+1]
				a.addLocal(nameTok.Value, baseOffset+nameTok.Offset)

				i++

				continue
			}

			if toks[i+1].Kind == parser.TokLBrace || toks[i+1].Kind == parser.TokLBracket {
				d := destructuringWalk{toks: toks, base: baseOffset, onDecl: a.addLocal, onDefault: func(from, to int) {
					scanTokensForUnused(toks[from:to], baseOffset, a)
				}}
				i = d.walk(i+1, 0)

				continue
			}
		}

		// 2. `local.name` (assignment declares if not yet declared; otherwise marks used)
		if low == "local" && prevKind != parser.TokDot && i+2 < len(toks) &&
			toks[i+1].Kind == parser.TokDot && toks[i+2].Kind == parser.TokIdent {
			nameTok := toks[i+2]

			nameLow := strings.ToLower(nameTok.Value)
			if isDirectAssignLHS(toks, i+2) {
				a.addLocal(nameTok.Value, baseOffset+nameTok.Offset)
			} else {
				a.use(nameLow)
			}

			i += 2

			continue
		}

		scanIndirectReads(toks, i, low, baseOffset, a)

		// 3. `arguments.name` or bare `arguments`
		if low == "arguments" && prevKind != parser.TokDot {
			if i+2 < len(toks) && toks[i+1].Kind == parser.TokDot && toks[i+2].Kind == parser.TokIdent {
				a.use(strings.ToLower(toks[i+2].Value))
				i += 2
			} else {
				a.usesAllArgs = true
			}

			continue
		}

		// 4. Script-tag call `cfhttp(..., result="local.httpResponse")` or
		// statement-form script tag `http url="..." result="local.httpResponse";`.
		if prevKind != parser.TokDot {
			scanScriptTagOutputForUnused(toks, i, low, baseOffset, a)
		}

		// 5. Member access after `.` does not count as a standalone variable use.
		if prevKind == parser.TokDot {
			continue
		}

		// 6. Plain reassignment `x = expr` is a write, not a read.
		if isDirectAssignLHS(toks, i) {
			continue
		}

		// 7. Struct literal key `key:` is not a variable read.
		if i+1 < len(toks) && toks[i+1].Kind == parser.TokColon && namesBeforeColon(prevKind) {
			continue
		}

		a.use(low)
	}
}

// scanIndirectReads records the locals that toks[idx], called low, reads
// without naming them there: the local scope as a whole, or a string run as an
// expression.
func scanIndirectReads(toks []parser.Token, idx int, low string, baseOffset int, a *unusedFuncAnalysis) {
	if idx > 0 && toks[idx-1].Kind == parser.TokDot {
		return
	}

	if low == "local" && readsScope(toks, idx) {
		a.usesAllLocals = true
	}

	if evaluatesString[low] && tokAt(toks, idx+1).Kind == parser.TokLParen && tokAt(toks, idx+2).Kind == parser.TokString {
		text := tokAt(toks, idx+2)
		scanTokensForUnused(a.tokens.of(unquoteCFMLString(text.Value)), baseOffset+text.Offset, a)
	}
}

// readsScope reports whether toks[idx], a scope's name, is read as a whole or
// under a key it does not say, rather than assigned (`local = {}`,
// `local[k] = 1`) or named as a key.
func readsScope(toks []parser.Token, idx int) bool {
	if isDirectAssignLHS(toks, idx) || isMemberAssignLHS(toks, idx) {
		return false
	}

	return idx+1 >= len(toks) || toks[idx+1].Kind != parser.TokColon
}

// isDirectAssignLHS reports whether toks[idx] is directly followed by `=` (and not
// `==`, `!=`, `<=`, `>=`, or a subscript/member like `foo[bar] = 1`).
func isDirectAssignLHS(toks []parser.Token, idx int) bool {
	if idx+1 >= len(toks) {
		return false
	}

	if toks[idx+1].Kind != parser.TokEquals {
		return false
	}

	// Ensure it's not `==` (two adjacent TokEquals or TokEqEq).
	if idx+2 < len(toks) && toks[idx+2].Kind == parser.TokEquals && toks[idx+2].Offset == toks[idx+1].Offset+1 {
		return false
	}

	return true
}

func scanScriptTagOutputForUnused(toks []parser.Token, i int, low string, baseOffset int, a *unusedFuncAnalysis) {
	attrs := scriptTagOutputAttrs[low]
	if len(attrs) == 0 && !strings.HasPrefix(low, "cf") {
		attrs = scriptTagOutputAttrs["cf"+low]
	}

	if len(attrs) == 0 {
		return
	}

	if i+1 < len(toks) && toks[i+1].Kind == parser.TokLParen {
		scanScriptTagCallForUnused(toks, i+2, baseOffset, attrs, a)
	} else if i+2 < len(toks) && toks[i+1].Kind == parser.TokIdent && toks[i+2].Kind == parser.TokEquals {
		scanScriptTagStmtForUnused(toks, i+1, baseOffset, attrs, a)
	}
}

func scanScriptTagCallForUnused(toks []parser.Token, startIdx, baseOffset int, attrs map[string]bool, a *unusedFuncAnalysis) {
	depth := 1
	for j := startIdx; j < len(toks) && depth > 0; j++ {
		switch toks[j].Kind {
		case parser.TokLParen:
			depth++
		case parser.TokRParen:
			depth--
		case parser.TokIdent:
			if depth == 1 && attrs[strings.ToLower(toks[j].Value)] &&
				j+2 < len(toks) && toks[j+1].Kind == parser.TokEquals && toks[j+2].Kind == parser.TokString {
				val := unquoteCFMLString(toks[j+2].Value)
				recordUnusedOutputVar(val, baseOffset+toks[j].Offset, a)
			}
		default:
		}
	}
}

func scanScriptTagStmtForUnused(toks []parser.Token, startIdx, baseOffset int, attrs map[string]bool, a *unusedFuncAnalysis) {
	depth := 0

	for j := startIdx; j < len(toks); j++ {
		switch toks[j].Kind {
		case parser.TokLParen, parser.TokLBracket:
			depth++
		case parser.TokRParen, parser.TokRBracket:
			if depth > 0 {
				depth--
			}
		case parser.TokSemicolon, parser.TokLBrace:
			if depth == 0 {
				return
			}
		case parser.TokIdent:
			if depth == 0 && attrs[strings.ToLower(toks[j].Value)] &&
				j+2 < len(toks) && toks[j+1].Kind == parser.TokEquals && toks[j+2].Kind == parser.TokString {
				val := unquoteCFMLString(toks[j+2].Value)
				recordUnusedOutputVar(val, baseOffset+toks[j].Offset, a)
			}
		default:
		}
	}
}

// forEachMarkupPart gives fn the markup in text in parts, comments blanked,
// each starting at a CF tag, or its end: no expression runs across one.
// A # is only a character elsewhere (`<a href="#top">`), and in a comment, so
// one there must not pair with the first # of an expression further on.
func forEachMarkupPart(text string, fn func(part string, off int)) {
	text = parser.BlankCFMLComments(text)
	start := 0

	for _, tag := range parser.CFTags(text) {
		fn(text[start:tag.Start], start)
		start = tag.Start
	}

	fn(text[start:], start)
}

func scanHashInterpolationsForUnused(text string, a *unusedFuncAnalysis) {
	forEachHashExpr(text, func(expr string, _ int) {
		sc := parser.NewSourceScanner(expr)

		var prev2, prev parser.Token

		for {
			tok := sc.NextSkipComments()
			if tok.Kind == parser.TokEOF {
				break
			}

			if tok.Kind != parser.TokIdent {
				prev2 = prev
				prev = tok

				continue
			}

			low := strings.ToLower(tok.Value)
			isAllowedDot := prev.Kind == parser.TokDot &&
				(strings.EqualFold(prev2.Value, "local") || strings.EqualFold(prev2.Value, "arguments") || strings.EqualFold(prev2.Value, "variables"))

			if prev.Kind != parser.TokDot || isAllowedDot {
				if low == "arguments" {
					prev2, prev = consumeHashArgumentsUse(tok, sc, a)

					continue
				}

				if low == "local" && prev.Kind != parser.TokDot && sc.PeekSkipComments().Kind != parser.TokDot {
					a.usesAllLocals = true
				}

				a.use(low)
			}

			prev2 = prev
			prev = tok
		}
	})
}

func consumeHashArgumentsUse(argTok parser.Token, sc *parser.Scanner, a *unusedFuncAnalysis) (prev2, prev parser.Token) {
	next := sc.NextSkipComments()
	if next.Kind == parser.TokDot {
		member := sc.NextSkipComments()
		if member.Kind == parser.TokIdent {
			a.use(strings.ToLower(member.Value))
		}

		return next, member
	}

	a.usesAllArgs = true

	return argTok, next
}
