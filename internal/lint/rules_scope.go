package lint

import (
	"cmp"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/parser"
)

func init() {
	registerScopeRules(DefaultRegistry)
}

func registerScopeRules(reg *Registry) {
	reg.Register(Rule{
		Code:            "MISSING_VAR",
		DefaultSeverity: "ERROR",
		Check:           checkMissingVar,
	})
	reg.Register(Rule{
		Code:            "ARG_VAR_CONFLICT",
		DefaultSeverity: "ERROR",
		Check:           checkArgVarConflict,
	})
	reg.Register(Rule{
		Code:            "ARG_VAR_MIXED",
		DefaultSeverity: "INFO",
		Check:           checkArgVarMixed,
	})
	reg.Register(Rule{
		Code:            "IMPLICIT_SCOPE",
		DefaultSeverity: "INFO",
		Check:           checkImplicitScope,
	})
}

var cfmlScopes = map[string]bool{
	"local": true, "arguments": true, "variables": true, "this": true, "super": true,
	"application": true, "session": true, "request": true, "server": true,
	"form": true, "url": true, "cookie": true, "cgi": true, "client": true,
	"cfcatch": true, "caller": true, "attributes": true, "thistag": true,
	"thread": true, "cfthread": true, "file": true,
	"cffile": true, "cfhttp": true, "cfquery": true, "cfstoredproc": true,
}

var cfmlKeywords = map[string]bool{
	"true": true, "false": true, "null": true, "yes": true, "no": true,
	"return": true, "if": true, "else": true, "elseif": true, "for": true, "in": true,
	"while": true, "do": true, "switch": true, "case": true, "default": true,
	"break": true, "continue": true, "try": true, "catch": true, "finally": true,
	"throw": true, "rethrow": true, "new": true, "var": true, "function": true,
	"component": true, "interface": true, "property": true, "import": true, "include": true,
	"param": true, "lock": true, "transaction": true, "savecontent": true, "abort": true,
	"exit": true, "and": true, "or": true, "not": true, "xor": true, "imp": true, "eqv": true,
	"eq": true, "neq": true, "lt": true, "lte": true, "le": true, "gt": true, "gte": true, "ge": true,
	"is": true, "contains": true, "does": true, "contain": true, "mod": true, "required": true, "public": true, "private": true,
	"package": true, "remote": true, "static": true, "final": true, "abstract": true,
	"any": true, "string": true, "numeric": true, "boolean": true, "struct": true,
	"array": true, "query": true, "void": true, "date": true, "binary": true, "xml": true,
}

// cfmlTypeNames are the cfmlKeywords that are only words for a type. CFML
// reserves none of them, so each is an ordinary variable name too: `struct =
// {}` in a function writes a variable, undeclared like any other.
var cfmlTypeNames = map[string]bool{
	"any": true, "string": true, "numeric": true, "boolean": true, "struct": true,
	"array": true, "query": true, "void": true, "date": true, "binary": true, "xml": true,
}

// reservedName reports whether low, a lowercased name given as a variable's,
// cannot be one of its own: a scope, or a word of the language.
func reservedName(low string) bool {
	return cfmlScopes[low] || cfmlKeywords[low] && !cfmlTypeNames[low]
}

// namesVariable reports whether toks[idx], a type's name, is written where only
// a variable's can be: declared with var, assigned, or a for-in loop's.
func namesVariable(toks []parser.Token, idx int, isFor bool) bool {
	prev, next := tokAt(toks, idx-1), tokAt(toks, idx+1)

	return prev.Kind == parser.TokIdent && strings.EqualFold(prev.Value, "var") ||
		isFor && next.Kind == parser.TokIdent && strings.EqualFold(next.Value, "in") ||
		isAssignLHS(toks, idx)
}

type funcScopeAnalysis struct {
	tokens          *tokenCache // nil reads each text itself
	funcName        string
	localModeModern bool
	params          map[string]bool
	vars            map[string]int // lowercased name -> first var decl offset
	localAssign     map[string]bool
	locals          scopedNames // vars and localAssign, by the callback declaring each
	argAssign       map[string]bool
	catchVars       map[string]bool
	closureParams   closureParams // each callback's own parameters
	bareWrites      []identUse
	bareReads       []identUse // all unscoped reads (used by ARG_VAR_MIXED)
	implicitReads   []identUse // single-identifier reads without `.member` (used by IMPLICIT_SCOPE)
	localOrVarReads []identUse // non-assignment `local.<name>` reads for ARG_VAR_MIXED
	argScoped       map[string]bool
	// tagPrefixes are the custom tag prefixes the template imports
	// (<cfimport prefix="x">) or the config names: ColdFusion evaluates the
	// #...# in their attributes wherever they stand, as in a <cf...> tag's.
	tagPrefixes map[string]bool
}

var queryLoopProperties = map[string]bool{
	"currentrow":  true,
	"recordcount": true,
	"columnlist":  true,
}

type identUse struct {
	name   string
	offset int
	// inside is set for a write that leaves the variable `name` itself as it
	// is: to a key or an element of it (`name.x = 1`), or to `variables.name`.
	inside bool
}

// scriptTagOutputAttrs is the attributes naming the variables each tag sets. A
// <cfcatch>'s is left out: the engine declares that one (catchVars).
var scriptTagOutputAttrs = func() map[string]map[string]bool {
	outputs := map[string]map[string]bool{}

	for _, tag := range parser.OutputTagNames() {
		if tag == "cfcatch" {
			continue
		}

		outputs[tag] = map[string]bool{}
		for _, attr := range parser.TagOutputs(tag) {
			outputs[tag][attr] = true
		}
	}

	return outputs
}()

var outputBindingTagNames = slices.Sorted(maps.Keys(scriptTagOutputAttrs))

// addVar records `var name` at offset, name lowercased.
func (a *funcScopeAnalysis) addVar(name string, offset int) {
	if _, exists := a.vars[name]; !exists {
		a.vars[name] = offset
	}

	a.locals.declare(name, offset)
}

// addLocalAssign records `local.name = …` at offset, name lowercased.
func (a *funcScopeAnalysis) addLocalAssign(name string, offset int) {
	a.localAssign[name] = true
	a.locals.declare(name, offset)
}

func hasModernLocalMode(header string) bool {
	low := strings.ToLower(header)

	for pos := 0; pos < len(low); {
		rel := strings.Index(low[pos:], "localmode")
		if rel < 0 {
			return false
		}

		idx := pos + rel
		pos = idx + len("localmode")

		if idx > 0 && isIdentChar(low[idx-1]) {
			continue
		}

		rest := strings.TrimSpace(low[pos:])
		if !strings.HasPrefix(rest, "=") {
			continue
		}

		val := strings.TrimSpace(rest[1:])
		val = strings.TrimLeft(val, `"'#`)

		if strings.HasPrefix(val, "modern") || strings.HasPrefix(val, "true") {
			return true
		}
	}

	return false
}

func isIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_'
}

func analyzeFunctionScope(tokens *tokenCache, content string, span *parser.FunctionSpan, closures *closureTree) *funcScopeAnalysis {
	a := &funcScopeAnalysis{
		tokens:          tokens,
		funcName:        span.Name,
		localModeModern: span.Start >= 0 && span.Body > span.Start && hasModernLocalMode(content[span.Start:span.Body]),
		params:          make(map[string]bool),
		vars:            make(map[string]int),
		localAssign:     make(map[string]bool),
		locals:          newScopedNames(closures),
		argAssign:       make(map[string]bool),
		catchVars:       make(map[string]bool),
		argScoped:       make(map[string]bool),
	}

	body := span.BodyText(content)
	if body == "" {
		return a
	}

	code := codeOf(span, body, span.Body)

	// 1. Collect parameter names (script params or <cfargument>).
	if span.Params >= 0 {
		if pText := span.ParamsText(content); pText != "" {
			collectScriptParamNames(pText, a.params)
		}
	} else {
		collectNamedTags(code.tags, "cfargument", a.params)
	}

	collectNamedTags(code.tags, "cfcatch", a.catchVars)

	// 2. Collect tag output attributes inside the function body.
	for _, tag := range parser.CFTags(code.tags, outputBindingTagNames...) {
		if tag.Close {
			continue
		}

		for attr := range scriptTagOutputAttrs[strings.ToLower(tag.Name)] {
			if val, ok := tag.Attr(attr); ok {
				recordOutputVarName(val, span.Body+tag.Start, a)
			}
		}
	}

	for _, tag := range parser.CFTags(code.tags, "cfparam") {
		if name, ok := tag.Attr("name"); ok && !tag.Close {
			recordParamName(name, span.Body+tag.Start, a)
		}
	}

	collectCustomTagReturnVars(code.tags, span.Body, func(val string, off int) {
		recordOutputVarName(val, off, a)
	})

	// 3. Scan the script and the <cfset> tags inside the function body.
	for _, r := range code.regions {
		if r.Kind == parser.RegionScript {
			scanScriptBodyScope(r.Text, r.Offset, a)
		}
	}

	// Include cfif/cfelseif/cfreturn so CFTags advances past their quoted
	// string literals (e.g. regexes containing `"<cfset..."`).
	for _, tag := range parser.CFTags(code.tags, "cfset", "cfif", "cfelseif", "cfreturn") {
		if tag.Close || tag.Name != "cfset" {
			continue
		}

		txt := tag.Text()
		if len(txt) <= len(tag.Name)+2 {
			continue
		}

		innerStart := len(tag.Name) + 1
		scanScriptBodyScope(txt[innerStart:len(txt)-1], span.Body+tag.Start+innerStart, a)
	}

	slices.SortStableFunc(a.bareWrites, func(x, y identUse) int { return cmp.Compare(x.offset, y.offset) })
	slices.SortStableFunc(a.bareReads, func(x, y identUse) int { return cmp.Compare(x.offset, y.offset) })
	slices.SortStableFunc(a.implicitReads, func(x, y identUse) int { return cmp.Compare(x.offset, y.offset) })
	slices.SortStableFunc(a.localOrVarReads, func(x, y identUse) int { return cmp.Compare(x.offset, y.offset) })

	return a
}

// collectNamedTags adds to dst, in lower case, the name of each tag in text.
func collectNamedTags(text, tagName string, dst map[string]bool) {
	for _, tag := range parser.CFTags(text, tagName) {
		if name, ok := tag.Attr("name"); ok && !tag.Close && strings.TrimSpace(name) != "" {
			dst[strings.ToLower(strings.TrimSpace(name))] = true
		}
	}
}

func recordOutputVarName(raw string, offset int, a *funcScopeAnalysis) {
	val := strings.TrimSpace(raw)
	if val == "" || strings.Contains(val, "#") {
		return
	}

	low := strings.ToLower(val)
	if prefix, after, found := strings.Cut(low, "."); found {
		if prefix == "local" && after != "" {
			a.addLocalAssign(after, offset)
		}

		// `<cfparam name="VARIABLES.x">` sets x, which the page then reads
		// unscoped (`#x#`). The variables scope was skipped as a scope.
		if prefix == "variables" && after != "" {
			root, _, _ := strings.Cut(after, ".")
			a.bareWrites = append(a.bareWrites, identUse{name: val[len(prefix)+1 : len(prefix)+1+len(root)], offset: offset, inside: true})
		}

		if !reservedName(prefix) {
			a.bareWrites = append(a.bareWrites, identUse{name: val[:len(prefix)], offset: offset, inside: true})
		}

		return
	}

	if reservedName(low) {
		return
	}

	a.bareWrites = append(a.bareWrites, identUse{name: val, offset: offset})
}

// recordParamName records the variable a cfparam in a function gives a default,
// unless it is one of the function's arguments or has the variables scope.
func recordParamName(raw string, offset int, a *funcScopeAnalysis) {
	raw, _, _ = strings.Cut(raw, "[") // `rows[x]` is rows

	root, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(raw)), ".")
	if root != "variables" && !a.params[root] {
		recordOutputVarName(raw, offset, a)
	}
}

func collectScriptParamNames(paramsText string, dst map[string]bool) {
	sc := parser.NewSourceScanner(paramsText)

	var toks []parser.Token

	depth := 0
	flush := func() {
		var head []parser.Token

		hasEq := false

		for _, t := range toks {
			if t.Kind == parser.TokEquals {
				hasEq = true

				break
			}

			head = append(head, t)
		}

		if name := extractScriptParamName(head, hasEq); name != "" {
			dst[strings.ToLower(name)] = true
		}

		toks = toks[:0]
	}

	for cur := sc.NextSkipComments(); cur.Kind != parser.TokEOF; cur = sc.NextSkipComments() {
		switch cur.Kind {
		case parser.TokLParen, parser.TokLBracket, parser.TokLBrace:
			depth++

			toks = append(toks, cur)
		case parser.TokRParen, parser.TokRBracket, parser.TokRBrace:
			depth--

			toks = append(toks, cur)
		case parser.TokComma:
			if depth == 0 {
				flush()
			} else {
				toks = append(toks, cur)
			}
		default:
			toks = append(toks, cur)
		}
	}

	flush()
}

// extractScriptParamName extracts the parameter name from the tokens before `=`
// in a script parameter declaration, handling optional `required`, dotted types
// (`models.User u`), and trailing metadata attributes (`string beanPath hint="..."`).
func extractScriptParamName(head []parser.Token, hasEq bool) string {
	if len(head) > 0 && head[0].Kind == parser.TokIdent && strings.EqualFold(head[0].Value, "required") {
		head = head[1:]
	}

	if len(head) == 0 {
		return ""
	}

	// Skip an optional dotted type `ident(.ident)*` when followed by at least
	// one more identifier (the parameter name).
	idx := 0

	if head[0].Kind == parser.TokIdent {
		typeEnd := 1
		for typeEnd+1 < len(head) && head[typeEnd].Kind == parser.TokDot && head[typeEnd+1].Kind == parser.TokIdent {
			typeEnd += 2
		}

		if typeEnd < len(head) && head[typeEnd].Kind == parser.TokIdent {
			// Distinguish `[type, paramName, ...]` from untyped `[paramName, hint]`
			// followed by `="..."`.
			isUntypedHint := typeEnd == 1 && len(head) == 2 && hasEq && strings.EqualFold(head[1].Value, "hint")
			if !isUntypedHint {
				idx = typeEnd
			}
		}
	}

	if idx < len(head) && head[idx].Kind == parser.TokIdent {
		return head[idx].Value
	}

	return ""
}

type parenFrame struct {
	isFor           bool
	isClosureParams bool
	callName        string // lowercased callee name when this `(` is a call arg list
}

type braceKind uint8

const (
	braceBlock braceKind = iota
	braceStruct
	braceClosure
)

// blockStack is the braces open around a token.
type blockStack struct {
	kinds []braceKind
	// parenBase is how many parens were open where each block that is not a
	// struct literal began, after a 0 for the text itself: a statement in a
	// closure passed to a call is inside that call's paren, and is a statement
	// still.
	parenBase []int
}

func (b *blockStack) push(kind braceKind, parens int) {
	b.kinds = append(b.kinds, kind)

	if kind != braceStruct {
		b.parenBase = append(b.parenBase, parens)
	}
}

// pop removes the innermost brace; ok is false when none is open.
func (b *blockStack) pop() (kind braceKind, ok bool) {
	if len(b.kinds) == 0 {
		return braceBlock, false
	}

	kind = b.kinds[len(b.kinds)-1]
	b.kinds = b.kinds[:len(b.kinds)-1]

	if kind != braceStruct {
		b.parenBase = b.parenBase[:len(b.parenBase)-1]
	}

	return kind, true
}

// base is how many parens were open where the block being read began.
func (b *blockStack) base() int { return b.parenBase[len(b.parenBase)-1] }

var controlParenKeywords = map[string]bool{
	"if": true, "elseif": true, "while": true, "switch": true, "catch": true, "for": true, "function": true,
}

var scriptTagStmtKeywords = map[string]bool{
	"application": true, "lock": true, "transaction": true, "param": true, "savecontent": true,
	"setting": true, "mail": true, "http": true, "query": true, "storedproc": true,
	"wddx": true, "file": true, "directory": true, "thread": true, "cookie": true,
	"header": true, "content": true, "location": true, "log": true, "trace": true,
	"cache": true, "document": true, "pdf": true, "zip": true, "ftp": true,
	"schedule": true, "htmlhead": true, "htmlbody": true, "processingdirective": true,
	"flush": true, "exit": true, "abort": true, "throw": true, "invoke": true,
	"module": true, "execute": true, "dbinfo": true, "ldap": true, "imap": true,
	"pop": true, "feed": true, "image": true, "spreadsheet": true, "xml": true,
	"objectcache": true, "silent": true, "timer": true, "login": true,
	"loginuser": true, "logout": true, "registry": true, "index": true,
	"collection": true, "search": true, "exchange": true, "chart": true,
	"report": true, "print": true, "presentation": true, "sharepoint": true, "loop": true,
}

// opensScriptTagStmt reports whether low, a word followed by a name and an
// equals sign, opens a tag written as a statement: `include template="x"`,
// `zipparam source="y"`. Any documented tag does where a statement starts,
// which keeps `x = table` with no semicolon, above `n = 1`, two assignments.
func opensScriptTagStmt(low string, prev parser.Token) bool {
	if scriptTagStmtKeywords[low] {
		return true
	}

	switch prev.Kind {
	case parser.TokEOF, parser.TokSemicolon, parser.TokLBrace, parser.TokRBrace,
		parser.TokRParen: // `if (x) httpparam name="a";`
	default:
		if !strings.EqualFold(prev.Value, "else") {
			return false
		}
	}

	return low == "include" || !cfmlKeywords[low] && isScriptTagStatement(low)
}

func scanScriptBodyScope(text string, baseOffset int, a *funcScopeAnalysis) {
	scanScriptBodyScopeDepth(text, baseOffset, a, 0)
}

func scanScriptBodyScopeDepth(text string, baseOffset int, a *funcScopeAnalysis, initClosureDepth int) {
	toks := a.tokens.hashed(text)

	var (
		blocks              = blockStack{parenBase: []int{0}}
		parens              []parenFrame
		tagStmtName         string // non-empty inside `lock type="exclusive" name="..." {`
		closureDepth        = initClosureDepth
		pendingClosureBrace bool
		arrowExprParenDepth []int
	)

	popArrowExprs := func(maxParenDepth int) {
		for len(arrowExprParenDepth) > 0 && arrowExprParenDepth[len(arrowExprParenDepth)-1] >= maxParenDepth {
			arrowExprParenDepth = arrowExprParenDepth[:len(arrowExprParenDepth)-1]
			closureDepth--
		}
	}

	arrowLParens := findArrowParamLParens(toks)
	skipUntil := -1

	for i, cur := range toks {
		if i <= skipUntil {
			continue
		}

		prev2, prev, next := neighborTokens(toks, i)

		switch cur.Kind {
		case parser.TokSemicolon:
			if len(parens) == blocks.base() {
				tagStmtName = ""
				pendingClosureBrace = false

				popArrowExprs(0)
			}
		case parser.TokComma:
			popArrowExprs(len(parens))
		case parser.TokEquals:
			// Arrow operator `=>` starts either a block closure (`=> { ... }`) or
			// an expression-bodied closure (`=> expr`).
			if next.Kind == parser.TokGT && next.Offset == cur.Offset+1 {
				if tokAt(toks, i+2).Kind == parser.TokLBrace {
					pendingClosureBrace = true
				} else {
					arrowExprParenDepth = append(arrowExprParenDepth, len(parens))
					closureDepth++
				}
			}
		case parser.TokLBrace:
			kind := classifyScriptLBrace(toks, i, pendingClosureBrace, blocks.kinds)

			// A struct is an attribute's value (`cache={…}`), not the tag's body.
			if kind != braceStruct {
				tagStmtName = ""
			}

			if kind == braceClosure {
				pendingClosureBrace = false
				closureDepth++
			}

			blocks.push(kind, len(parens))
		case parser.TokRBrace:
			kind, ok := blocks.pop()
			if ok && kind == braceClosure && closureDepth > initClosureDepth {
				closureDepth--
			}

			if ok && kind != braceStruct {
				tagStmtName = "" // the block's last statement needs no `;`
			}
		case parser.TokLParen:
			parens = append(parens, classifyScriptLParen(toks, i, baseOffset, prev2, prev, arrowLParens[i], a))
		case parser.TokRParen:
			if len(parens) > 0 {
				top := parens[len(parens)-1]
				parens = parens[:len(parens)-1]

				if top.isClosureParams {
					pendingClosureBrace = true
				}

				popArrowExprs(len(parens) + 1)
			}
		case parser.TokString:
			scanStringForScope(text, cur, baseOffset, a, closureDepth)
		case parser.TokLBracket:
			skipUntil = max(skipUntil, destructuringWrite(text, toks, i, baseOffset, a))
		case parser.TokIdent:
			if end := tryDestructuringScopeVar(toks, i, baseOffset, cur, next, a); end >= 0 {
				skipUntil = end

				continue
			}

			if handleScriptIdentToken(toks, i, baseOffset, prev2, prev, cur, next, blocks.kinds, parens, blocks.base(), &tagStmtName, closureDepth > 0, a) {
				continue
			}
		default:
		}
	}
}

// scanStringForScope scans the `#expr#` interpolations inside str, a string
// literal of text (e.g. `"hello #event.getCurrentEvent()#"`), or the whole of a
// loop's condition, which is an expression itself.
func scanStringForScope(text string, str parser.Token, baseOffset int, a *funcScopeAnalysis, closureDepth int) {
	if parser.IsLoopCondition(text, str.Offset) {
		scanScriptBodyScopeDepth(unquoteCFMLString(str.Value), baseOffset+str.Offset+1, a, closureDepth)

		return
	}

	forEachStringHashExpr(str, func(expr string, relOff int) {
		scanScriptBodyScopeDepth(expr, baseOffset+str.Offset+relOff, a, closureDepth)
	})
}

// endsStatement reports whether next ends the statement whose last token is
// cur: a semicolon, the block's brace, the text's end, or a new line's word.
func endsStatement(cur, next parser.Token) bool {
	return next.Kind == parser.TokSemicolon || next.Kind == parser.TokRBrace || next.Kind == parser.TokEOF ||
		parser.LineEndsStatement(cur, next)
}

func handleScriptIdentToken(toks []parser.Token, idx, baseOffset int, prev2, prev, cur, next parser.Token, braceKinds []braceKind, parens []parenFrame, parenBase int, tagStmtName *string, inClosure bool, a *funcScopeAnalysis) bool {
	// `param numeric total;`, which gives no default.
	if endsStatement(cur, next) && prev.Kind == parser.TokIdent && prev2.Kind == parser.TokIdent &&
		strings.EqualFold(prev2.Value, "param") && tokAt(toks, idx-3).Kind != parser.TokDot {
		recordParamName(cur.Value, baseOffset+cur.Offset, a)

		return true
	}

	// Single-parameter arrow closure `item => ...`.
	if next.Kind == parser.TokEquals && tokAt(toks, idx+2).Kind == parser.TokGT && tokAt(toks, idx+2).Offset == next.Offset+1 {
		a.addClosureParams(toks, idx, idx, baseOffset, map[string]bool{strings.ToLower(cur.Value): true})

		return true
	}

	// Detect script-tag statement header: `lock type="..." name="..." {` or
	// `application action="update" ...;`.
	if len(parens) == parenBase && *tagStmtName == "" && prev.Kind != parser.TokDot &&
		next.Kind == parser.TokIdent && tokAt(toks, idx+2).Kind == parser.TokEquals {
		// The tag may be spelled whole: `cfinvoke component="x" method="y";`.
		if low := strings.TrimPrefix(strings.ToLower(cur.Value), "cf"); opensScriptTagStmt(low, prev) {
			*tagStmtName = "cf" + low

			return true
		}
	}

	inStructLit := len(braceKinds) > 0 && braceKinds[len(braceKinds)-1] == braceStruct

	// A block inside a call, a callback's body, is no part of its arguments:
	// `x = 1` there is a write, not an argument called x.
	var topParen parenFrame
	if len(parens) > parenBase {
		topParen = parens[len(parens)-1]
	}

	recordScriptIdent(toks, idx, baseOffset, prev2, prev, cur, next, inStructLit, inClosure, topParen, *tagStmtName, a)

	return false
}

// isCaseLabelColon reports whether toks[colon] ends a `case x:` or
// `default:` label, so a `{` after it opens a block, not a struct literal
// (`case "1": { a = 2; break; }`): the statement it ends starts with case or
// default, after a `;`, a line break that ends one, a `}` or a block's `{`. A struct key named case or
// default (`{default: {}}`) follows a struct literal's `{` and is not one.
func isCaseLabelColon(toks []parser.Token, colon int, braceKinds []braceKind) bool {
	j := colon - 1
	for j >= 0 {
		k := toks[j].Kind
		if k == parser.TokSemicolon || k == parser.TokRBrace || k == parser.TokLBrace || k == parser.TokColon ||
			parser.LineEndsStatement(toks[j], toks[j+1]) {
			break
		}

		j--
	}

	if j >= 0 && toks[j].Kind == parser.TokLBrace && len(braceKinds) > 0 && braceKinds[len(braceKinds)-1] == braceStruct {
		return false
	}

	if j >= 0 && toks[j].Kind == parser.TokColon && !isCaseLabelColon(toks, j, braceKinds) {
		return false
	}

	first := tokAt(toks, j+1)

	return first.Kind == parser.TokIdent && (strings.EqualFold(first.Value, "case") || strings.EqualFold(first.Value, "default"))
}

func classifyScriptLBrace(toks []parser.Token, idx int, pendingClosureBrace bool, braceKinds []braceKind) braceKind {
	prev := tokAt(toks, idx-1)

	if pendingClosureBrace {
		return braceClosure
	}

	if prev.Kind == parser.TokEquals || prev.Kind == parser.TokLParen ||
		prev.Kind == parser.TokComma || prev.Kind == parser.TokLBracket ||
		prev.Kind == parser.TokColon || prev.Kind == parser.TokQuestion ||
		(prev.Kind == parser.TokIdent && strings.EqualFold(prev.Value, "return")) {
		if prev.Kind == parser.TokColon && isCaseLabelColon(toks, idx-1, braceKinds) {
			return braceBlock
		}

		return braceStruct
	}

	return braceBlock
}

func classifyScriptLParen(toks []parser.Token, lpIdx, baseOffset int, prev2, prev parser.Token, isArrow bool, a *funcScopeAnalysis) parenFrame {
	f := parenFrame{}

	switch {
	case isArrow:
		a.collectClosureParams(toks, lpIdx, baseOffset)
	case prev.Kind == parser.TokRBracket || prev.Kind == parser.TokRParen || prev.Kind == parser.TokString:
		f.callName = "<call>"
	case prev.Kind == parser.TokIdent:
		lowPrev := strings.ToLower(prev.Value)
		switch {
		case lowPrev == "for":
			f.isFor = true
		case lowPrev == "catch":
			collectCatchVarName(toks, lpIdx, a.catchVars)
		case lowPrev == "function":
			a.collectClosureParams(toks, lpIdx, baseOffset)

			f.isClosureParams = true
		case prev2.Kind == parser.TokIdent && strings.EqualFold(prev2.Value, "function"):
			// Named function declaration inside a .cfm <cfscript> block:
			// `function helper(any a, any b) { ... }`.
			a.collectClosureParams(toks, lpIdx, baseOffset)
		case !controlParenKeywords[lowPrev]:
			f.callName = lowPrev
		}
	}

	return f
}

// namesIslandTag reports whether cur, low in lower case, is the name in
// `<cfxml` or `</cfxml>`: script may hold tags between two lines of three
// backticks.
func namesIslandTag(prev2, prev, cur parser.Token, low string) bool {
	name, ok := strings.CutPrefix(low, "cf")
	if !ok || prev.Offset+1 != cur.Offset {
		return false
	}

	opens := prev.Kind == parser.TokLT || prev.Kind == parser.TokSlash && prev2.Kind == parser.TokLT

	return opens && isScriptTagStatement(name)
}

// inCatchHeader reports whether toks[idx] sits inside a `catch (...)` header,
// walking back over optional dotted exception type identifiers to `catch (`.
func inCatchHeader(toks []parser.Token, idx int) bool {
	j := idx - 1
	for j >= 0 && (toks[j].Kind == parser.TokIdent || toks[j].Kind == parser.TokDot) {
		j--
	}

	return j >= 1 && toks[j].Kind == parser.TokLParen &&
		toks[j-1].Kind == parser.TokIdent && strings.EqualFold(toks[j-1].Value, "catch")
}

// recordCatchIdent handles a name in a catch's parentheses, `catch (e)` or
// `catch (NotFound e)`, and reports whether it was one: the variable is
// declared, and the type is no variable.
func recordCatchIdent(toks []parser.Token, idx int, next parser.Token, low string, a *funcScopeAnalysis) bool {
	if !inCatchHeader(toks, idx) {
		return false
	}

	switch next.Kind {
	case parser.TokIdent, parser.TokDot:
		return true
	case parser.TokRParen:
		a.catchVars[low] = true

		return true
	default:
		return false
	}
}

func recordScriptIdent(toks []parser.Token, idx, baseOffset int, prev2, prev, cur, next parser.Token, inStructLit, inClosure bool, topParen parenFrame, tagStmtName string, a *funcScopeAnalysis) {
	if recordScopedMemberIdent(toks, idx, baseOffset, prev2, prev, cur, a) {
		return
	}

	// Skip member accesses (`.foo`), numeric struct key continuations (`.1.title`),
	// function calls (`foo(`), struct keys (`foo:`), `new pkg.Component(...)`,
	// and keywords/scopes.
	if prev.Kind == parser.TokDot || next.Kind == parser.TokLParen ||
		next.Kind == parser.TokColon && namesBeforeColon(prev.Kind) {
		return
	}

	if namesNoVariable(toks, idx, prev) {
		return
	}

	low := strings.ToLower(cur.Value)
	if namesIslandTag(prev2, prev, cur, low) {
		return
	}

	if reservedName(low) || cfmlTypeNames[low] && !namesVariable(toks, idx, topParen.isFor) {
		return
	}

	if recordCatchIdent(toks, idx, next, low, a) {
		return
	}

	// `var x` declaration.
	if prev.Kind == parser.TokIdent && strings.EqualFold(prev.Value, "var") {
		a.addVar(low, baseOffset+cur.Offset)

		return
	}

	// Script-tag statement attribute (`lock type="exclusive" name="..." {`).
	if tagStmtName != "" && next.Kind == parser.TokEquals && isStandaloneEquals(cur, next, tokAt(toks, idx+2)) {
		if tagStmtName == "cfparam" {
			recordScriptParam(prev, cur, tokAt(toks, idx+2), baseOffset, a)

			return
		}

		if attrs := scriptTagOutputAttrs[tagStmtName]; attrs != nil && attrs[low] {
			if valTok := tokAt(toks, idx+2); valTok.Kind == parser.TokString && len(valTok.Value) >= 2 {
				recordOutputVarName(valTok.Value[1:len(valTok.Value)-1], baseOffset+cur.Offset, a)
			}
		}

		return
	}

	// Named argument inside a function or script-tag call `fn(arg=val)`.
	if topParen.callName != "" && next.Kind == parser.TokEquals && isStandaloneEquals(cur, next, tokAt(toks, idx+2)) {
		if topParen.callName == "cfparam" {
			recordScriptParam(prev, cur, tokAt(toks, idx+2), baseOffset, a)

			return
		}

		if attrs := scriptTagOutputAttrs[topParen.callName]; attrs != nil && attrs[low] {
			if valTok := tokAt(toks, idx+2); valTok.Kind == parser.TokString && len(valTok.Value) >= 2 {
				recordOutputVarName(valTok.Value[1:len(valTok.Value)-1], baseOffset+cur.Offset, a)
			}
		}

		return
	}

	// `for (item in expr)` without `var`.
	if topParen.isFor && next.Kind == parser.TokIdent && strings.EqualFold(next.Value, "in") {
		a.bareWrites = append(a.bareWrites, identUse{name: cur.Value, offset: baseOffset + cur.Offset})

		return
	}

	// Struct literal key `{ a = 1 }`, or an ordered struct's `[ a = 1, b = 2 ]`.
	inOrdered := prev.Kind == parser.TokLBracket || prev.Kind == parser.TokComma && !topParen.isFor
	if (inStructLit || inOrdered) && next.Kind == parser.TokEquals {
		return
	}

	// Bare or dotted/indexed assignment `x = ...`, `x.y = ...`, `x["y"] = ...`.
	if isAssignLHS(toks, idx) {
		inside := next.Kind == parser.TokDot || next.Kind == parser.TokLBracket
		a.bareWrites = append(a.bareWrites, identUse{name: cur.Value, offset: baseOffset + cur.Offset, inside: inside})

		return
	}

	// Inside an inner closure, `arguments` refers to the closure's own arguments,
	// so referencing an enclosing function's parameter unscoped is required by
	// CFML lexical capture and is not ARG_VAR_MIXED.
	if !inClosure {
		a.bareReads = append(a.bareReads, identUse{name: cur.Value, offset: baseOffset + cur.Offset})
	}

	// Matching ImplicitScopeChecker: only single-identifier reads (not dotted
	// object/member chains like `persist.getThing(...)` or `_sqlHelper.valLeft(...)`)
	// and non-query-loop properties are candidates for IMPLICIT_SCOPE.
	if next.Kind != parser.TokDot && !queryLoopProperties[low] && !comparisonWord(prev, cur, next) {
		a.implicitReads = append(a.implicitReads, identUse{name: cur.Value, offset: baseOffset + cur.Offset})
	}
}

// namesNoVariable reports whether the word at idx, after prev, is a numeric
// key's continuation (`.1.title`), a component's in `new Name`, or part of a
// static path.
func namesNoVariable(toks []parser.Token, idx int, prev parser.Token) bool {
	return prev.Kind == parser.TokNumber && strings.HasSuffix(prev.Value, ".") ||
		prev.Kind == parser.TokIdent && strings.EqualFold(prev.Value, "new") ||
		inStaticPath(toks, idx)
}

// inStaticPath reports whether the word at idx is part of a component's or a
// class's name before `::`, or the static member after it, and so no variable:
// each word of `models.Svc::MAX` and `java:Double::NaN`.
func inStaticPath(toks []parser.Token, idx int) bool {
	if tokAt(toks, idx-1).Kind == parser.TokDoubleColon {
		return true
	}

	for i := idx + 1; ; i += 2 {
		switch tokAt(toks, i).Kind {
		case parser.TokDoubleColon:
			return true
		case parser.TokDot:
		case parser.TokColon:
			if i != idx+1 || !strings.EqualFold(toks[idx].Value, "java") {
				return false
			}
		default:
			return false
		}

		if tokAt(toks, i+1).Kind != parser.TokIdent {
			return false
		}
	}
}

// comparisonWord reports whether cur is a word of `GREATER THAN`, `LESS THAN OR
// EQUAL TO` or `EQUAL`, each a variable's name elsewhere.
func comparisonWord(prev, cur, next parser.Token) bool {
	after := strings.ToLower(next.Value)

	switch strings.ToLower(cur.Value) {
	case "greater", "less":
		return after == "than"
	case "than":
		return strings.EqualFold(prev.Value, "greater") || strings.EqualFold(prev.Value, "less")
	case "to":
		return strings.EqualFold(prev.Value, "equal")
	case "equal":
		return next.Kind == parser.TokString || next.Kind == parser.TokNumber || next.Kind == parser.TokIdent && !cfmlKeywords[after]
	default:
		return false
	}
}

// recordScriptParam records the variable that the attribute cur of a script
// `param` gives a default: `param name="x"`, or cur itself in `param x = 1`.
func recordScriptParam(prev, cur, value parser.Token, baseOffset int, a *funcScopeAnalysis) {
	switch {
	case strings.EqualFold(cur.Value, "name"):
		if value.Kind == parser.TokString && len(value.Value) >= 2 {
			recordParamName(value.Value[1:len(value.Value)-1], baseOffset+cur.Offset, a)
		}
	case strings.EqualFold(prev.Value, "param"):
		recordParamName(cur.Value, baseOffset+cur.Offset, a)
	}
}

func recordScopedMemberIdent(toks []parser.Token, idx, baseOffset int, prev2, prev, cur parser.Token, a *funcScopeAnalysis) bool {
	if prev.Kind != parser.TokDot || prev2.Kind != parser.TokIdent {
		return false
	}

	switch {
	case strings.EqualFold(prev2.Value, "arguments"):
		low := strings.ToLower(cur.Value)
		a.argScoped[low] = true

		if isAssignLHS(toks, idx) {
			a.argAssign[low] = true
		}

		return true
	case strings.EqualFold(prev2.Value, "local"):
		next := tokAt(toks, idx+1)
		inFor := next.Kind == parser.TokIdent && strings.EqualFold(next.Value, "in") && // for ( local.x in …
			tokAt(toks, idx-3).Kind == parser.TokLParen && strings.EqualFold(tokAt(toks, idx-4).Value, "for")

		inParam := endsStatement(cur, next) && strings.EqualFold(tokAt(toks, idx-4).Value, "param") // param numeric local.x;

		if inFor || inParam || isAssignLHS(toks, idx) {
			a.addLocalAssign(strings.ToLower(cur.Value), baseOffset+cur.Offset)
		} else {
			a.localOrVarReads = append(a.localOrVarReads, identUse{name: cur.Value, offset: baseOffset + cur.Offset})
		}

		return true
	case strings.EqualFold(prev2.Value, "variables"):
		// Component `variables.<name>` is component scope, not local scope;
		// do not flag it as ARG_VAR_MIXED when an argument shares the name.
		return true
	default:
		return false
	}
}

func tokAt(toks []parser.Token, i int) parser.Token {
	if i < 0 || i >= len(toks) {
		return parser.Token{}
	}

	return toks[i]
}

// scanCFMLScriptTokens tokenizes CFScript/CFML expressions while properly
// keeping CFML string literals with nested quotes inside `#...#` interpolations
// (e.g. `"#result[i]["item#j#_desc"]#"`) as single TokString tokens.
func scanCFMLScriptTokens(text string) []parser.Token {
	if !strings.ContainsRune(text, '#') && !strings.Contains(text, "<!---") {
		return sourceTokens(text)
	}

	var toks []parser.Token

	pos := 0
	for pos < len(text) {
		// Find next quote or comment start; scan non-string segments with SourceScanner.
		qIdx := findNextQuoteOrComment(text, pos)
		if qIdx < 0 {
			toks = appendScannerTokens(toks, text[pos:], pos)

			break
		}

		if qIdx > pos {
			toks = appendScannerTokens(toks, text[pos:qIdx], pos)
		}

		end := parser.SkipOpaque(text, qIdx)
		if end < 0 {
			end = len(text) // a string left open
		}

		if c := text[qIdx]; c != '"' && c != '\'' {
			pos = end // a comment

			continue
		}

		toks = append(toks, parser.Token{
			Kind:   parser.TokString,
			Value:  text[qIdx:end],
			Offset: qIdx,
		})
		pos = end
	}

	return toks
}

func appendScannerTokens(dst []parser.Token, segment string, baseOffset int) []parser.Token {
	sc := parser.NewSourceScanner(segment)
	for t := sc.NextSkipComments(); t.Kind != parser.TokEOF; t = sc.NextSkipComments() {
		t.Offset += baseOffset
		dst = append(dst, t)
	}

	return dst
}

func findNextQuoteOrComment(s string, start int) int {
	for i := start; i < len(s); i++ {
		switch s[i] {
		case '"', '\'':
			return i
		case '/':
			if i+1 < len(s) && (s[i+1] == '/' || s[i+1] == '*') {
				return i
			}
		case '<':
			if strings.HasPrefix(s[i:], "<!---") {
				return i
			}
		}
	}

	return -1
}

// forEachStringHashExpr invokes fn for each unescaped `#expr#` interpolation
// inside a CFML string literal token, passing the expression text and its byte
// offset relative to tok.Offset while respecting nested quotes inside `#...#`.
func forEachStringHashExpr(tok parser.Token, fn func(expr string, relOff int)) {
	val := tok.Value
	if len(val) < 4 || !strings.ContainsRune(val, '#') {
		return
	}

	// Strip surrounding quotes; track offset 1 for the opening quote.
	inner := val[1 : len(val)-1]

	for i := 0; i < len(inner); {
		if inner[i] != '#' {
			i++

			continue
		}

		// Escaped `##`.
		if i+1 < len(inner) && inner[i+1] == '#' {
			i += 2

			continue
		}

		end, _ := parser.HashExprEnd(inner, i)
		if end < 0 {
			return
		}

		expr := inner[i+1 : end]
		if strings.TrimSpace(expr) != "" {
			fn(expr, 1+i+1)
		}

		i = end + 1
	}
}

// findArrowParamLParens returns the set of `(` token indices in toks whose
// matching `)` is immediately followed by `=>`, in a single O(T) pass.
func findArrowParamLParens(toks []parser.Token) map[int]bool {
	var (
		open []int
		out  map[int]bool
	)

	for i := range toks {
		switch toks[i].Kind {
		case parser.TokLParen:
			open = append(open, i)
		case parser.TokRParen:
			if len(open) == 0 {
				continue
			}

			lp := open[len(open)-1]
			open = open[:len(open)-1]

			if i+2 < len(toks) && toks[i+1].Kind == parser.TokEquals && toks[i+2].Kind == parser.TokGT && toks[i+2].Offset == toks[i+1].Offset+1 {
				if out == nil {
					out = make(map[int]bool)
				}

				out[lp] = true
			}
		default:
		}
	}

	return out
}

// collectCatchVarName records the catch variable from a `catch (...)` header
// starting at the `(` token index lpIdx (handles `catch (e)`, `catch (any e)`,
// `catch ("Custom.Type" e)`, `catch (java.lang.Exception e)`, `catch (any var e)`).
func collectCatchVarName(toks []parser.Token, lpIdx int, dst map[string]bool) {
	depth := 1

	var lastIdent string

	for j := lpIdx + 1; j < len(toks) && depth > 0; j++ {
		switch toks[j].Kind {
		case parser.TokLParen:
			depth++
		case parser.TokRParen:
			depth--
		case parser.TokIdent:
			if depth == 1 {
				lastIdent = toks[j].Value
			}
		default:
		}
	}

	if lastIdent != "" {
		dst[strings.ToLower(lastIdent)] = true
	}
}

// collectClosureParamNames extracts parameter names from a `function(...)`
// token sequence starting at the `(` token index lpIdx, and returns the index
// of the `)` that ends it, or len(toks).
func collectClosureParamNames(toks []parser.Token, lpIdx int, dst map[string]bool) (closing int) {
	depth := 1

	var param []parser.Token

	flush := func() {
		var head []parser.Token

		for _, t := range param {
			if t.Kind == parser.TokEquals {
				break
			}

			head = append(head, t)
		}

		if len(head) > 0 {
			last := head[len(head)-1]
			if last.Kind == parser.TokIdent {
				dst[strings.ToLower(last.Value)] = true
			}
		}

		param = param[:0]
	}

	for j := lpIdx + 1; j < len(toks) && depth > 0; j++ {
		t := toks[j]
		switch t.Kind {
		case parser.TokLParen, parser.TokLBracket, parser.TokLBrace:
			depth++

			param = append(param, t)
		case parser.TokRParen, parser.TokRBracket, parser.TokRBrace:
			depth--
			if depth == 0 {
				flush()

				return j
			}

			param = append(param, t)
		case parser.TokComma:
			if depth == 1 {
				flush()
			} else {
				param = append(param, t)
			}
		default:
			param = append(param, t)
		}
	}

	return len(toks)
}

// isAssignLHS reports whether the identifier at toks[idx] is the root of an
// assignment LHS (`x = ...`, `x.y = ...`, `x["y"] = ...`, `x.y.[z] = ...`).
func isAssignLHS(toks []parser.Token, idx int) bool {
	j := idx + 1
	for j < len(toks) {
		switch toks[j].Kind {
		case parser.TokDot:
			if j+1 >= len(toks) {
				return false
			}

			if toks[j+1].Kind == parser.TokIdent || toks[j+1].Kind == parser.TokNumber {
				j += 2

				continue
			}

			if toks[j+1].Kind == parser.TokLBracket {
				j = skipBracketGroup(toks, j+1)
				if j < 0 {
					return false
				}

				continue
			}

			return false
		case parser.TokLBracket:
			j = skipBracketGroup(toks, j)
			if j < 0 {
				return false
			}
		case parser.TokEquals:
			return isStandaloneEquals(toks[j-1], toks[j], tokAt(toks, j+1))
		case parser.TokAmpersand, parser.TokPlus, parser.TokMinus, parser.TokStar, parser.TokSlash, parser.TokPercent:
			// Compound assignment (`&=`, `+=`, `-=`, `*=`, `/=`, `%=`).
			return j+1 < len(toks) && toks[j+1].Kind == parser.TokEquals && toks[j+1].Offset == toks[j].Offset+1
		default:
			return false
		}
	}

	return false
}

func skipBracketGroup(toks []parser.Token, start int) int {
	depth := 1

	for j := start + 1; j < len(toks); j++ {
		switch toks[j].Kind {
		case parser.TokLBracket:
			depth++
		case parser.TokRBracket:
			depth--
			if depth == 0 {
				return j + 1
			}
		default:
		}
	}

	return -1
}

// checkMissingVar reports a write to a name the function never declares. One
// inside a query loop counts too, unless a query in the file names it in its
// SQL: it may then be the column.
func checkMissingVar(fc *FileContext) []report.Issue {
	var columns map[string]bool

	qSpans := queryLoopSpans(fc.Text())
	config := coldBoxConfigNames(fc)

	return checkUnscopedUses(fc, func(a *funcScopeAnalysis) []identUse {
		if a.localModeModern {
			return nil
		}

		if len(qSpans) == 0 && len(config) == 0 {
			return a.bareWrites
		}

		filtered := make([]identUse, 0, len(a.bareWrites))

		for _, u := range a.bareWrites {
			if config[strings.ToLower(u.name)] {
				continue
			}

			if offsetInAnyRange(u.offset, qSpans) {
				if columns == nil {
					columns = sqlWords(fc)
				}

				if columns[strings.ToLower(u.name)] {
					continue
				}
			}

			filtered = append(filtered, u)
		}

		return filtered
	}, "Variable %s is not declared with a var statement.")
}

// sqlWords is every word, lowercased, in the SQL of the file's <cfquery> tags:
// their bodies without the CF tags in them.
func sqlWords(fc *FileContext) map[string]bool {
	words := make(map[string]bool)
	start, depth := 0, 0

	add := func(sql string) {
		for _, w := range strings.FieldsFunc(sql, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' }) {
			words[strings.ToLower(w)] = true
		}
	}

	src := fc.BlankedText()

	for _, tag := range fc.Tags() {
		if depth > 0 && tag.Start > start {
			add(src[start:tag.Start])
		}

		start = tag.Start + len(tag.Text())

		if strings.EqualFold(tag.Name, "cfquery") {
			if tag.Close {
				depth = 0
			} else {
				depth = 1
			}
		}
	}

	return words
}

func issueInFunc(fc *FileContext, offset int, msg, variable, funcName string) report.Issue {
	iss := fc.IssueAt(offset, msg, variable)
	if len(iss.Locations) > 0 {
		iss.Locations[0].Function = funcName
	}

	return iss
}

func checkUnscopedUses(fc *FileContext, pick func(*funcScopeAnalysis) []identUse, msgFmt string) []report.Issue {
	compVars := collectComponentVars(fc)

	var out []report.Issue

	for _, a := range fc.functionScopes() {
		reported := map[string]bool{}

		for _, u := range pick(a) {
			low := strings.ToLower(u.name)
			if reported[low] || a.params[low] || a.locals.declaredAt(low, u.offset) || a.argAssign[low] || a.boundAt(low, u.offset) || compVars[low] {
				continue
			}

			reported[low] = true

			msg := fmt.Sprintf(msgFmt, u.name)
			out = append(out, issueInFunc(fc, u.offset, msg, u.name, a.funcName))
		}
	}

	return out
}

func checkArgVarConflict(fc *FileContext) []report.Issue {
	var out []report.Issue

	for _, a := range fc.functionScopes() {
		reported := map[string]bool{}

		for name, off := range a.vars {
			if a.params[name] {
				reported[name] = true
				msg := fmt.Sprintf("Variable %s conflicts with function argument of the same name.", name)
				out = append(out, issueInFunc(fc, off, msg, name, a.funcName))
			}
		}

		// An unscoped assignment to an argument's name conflicts too. Setting
		// a key of the argument (`prc.title = 1`, as every ColdBox handler
		// does) uses it and makes no variable.
		for _, w := range a.bareWrites {
			low := strings.ToLower(w.name)
			if w.inside || !a.params[low] || reported[low] {
				continue
			}

			reported[low] = true
			msg := fmt.Sprintf("Variable %s conflicts with function argument of the same name.", w.name)
			out = append(out, issueInFunc(fc, w.offset, msg, w.name, a.funcName))
		}
	}

	return out
}

func checkArgVarMixed(fc *FileContext) []report.Issue {
	var out []report.Issue

	page := analyzeCFMScope(fc)
	inTags := fc.readsInFunctions(page.bareReads)

	for i, a := range fc.functionScopes() {
		reported := map[string]bool{}

		// Merge bareReads and localOrVarReads in source order so the first
		// offending reference wins per argument (matching ArgVarChecker).
		all := slices.Concat(a.bareReads, a.localOrVarReads, inTags[i])
		slices.SortStableFunc(all, func(x, y identUse) int { return cmp.Compare(x.offset, y.offset) })

		for _, r := range all {
			low := strings.ToLower(r.name)
			if reported[low] || !a.params[low] || a.closureParams.at(low, r.offset) {
				continue
			}

			reported[low] = true

			msg := fmt.Sprintf("Variable %s should not be referenced in local and argument scope.", r.name)
			out = append(out, issueInFunc(fc, r.offset, msg, r.name, a.funcName))
		}
	}

	return out
}

// readsInFunctions is which of reads, a page's own, are inside each function,
// by its place in functionScopes: those in a tag function's tags and text,
// which the function's scan leaves out.
func (fc *FileContext) readsInFunctions(reads []identUse) map[int][]identUse {
	bodies := fc.functionBodies()
	in := map[int][]identUse{}

	for _, u := range reads {
		if at := bodies.around(u.offset); at >= 0 {
			in[at] = append(in[at], u)
		}
	}

	return in
}

func checkImplicitScope(fc *FileContext) []report.Issue {
	compVars := sharedVars(fc)

	funcs := fc.ParseResult().Funcs
	for i := range funcs {
		if funcs[i].Name != "" {
			compVars[strings.ToLower(funcs[i].Name)] = true
		}
	}

	loops := queryLoops(fc)

	if strings.EqualFold(filepath.Ext(fc.Path), ".cfm") {
		return checkCFMImplicitScope(fc, compVars, loops)
	}

	var out []report.Issue

	page := analyzeCFMScope(fc)

	for _, w := range callerWrites(fc) {
		compVars[strings.ToLower(w.name)] = true
	}

	for _, w := range fileIncludedWrites(fc) {
		compVars[strings.ToLower(w.name)] = true
	}

	maps.Copy(compVars, collectionNames(fc))

	// The expressions in a tag function's tags and text, which its own scan
	// leaves out.
	inTags := fc.readsInFunctions(page.implicitReads)

	for i, a := range fc.functionScopes() {
		reported := map[string]bool{}

		reads := slices.Concat(a.implicitReads, inTags[i])
		slices.SortStableFunc(reads, func(x, y identUse) int { return cmp.Compare(x.offset, y.offset) })

		// Bare writes establish variables/local
		// scope in source order, so a read before the first write is still
		// flagged as IMPLICIT_SCOPE.
		firstWrite := firstWriteOffsets(a.bareWrites)

		for _, u := range reads {
			low := strings.ToLower(u.name)
			if reported[low] || a.params[low] || a.locals.declaredAt(low, u.offset) || a.boundAt(low, u.offset) || compVars[low] || loops.column(u.offset, low) {
				continue
			}

			if wOff, ok := firstWrite[low]; ok && wOff <= u.offset {
				continue
			}

			reported[low] = true

			msg := fmt.Sprintf("Variable %s referenced maybe implicit scope.", u.name)
			out = append(out, issueInFunc(fc, u.offset, msg, u.name, a.funcName))
		}
	}

	return out
}

// analyzeCFMScope reads a template's writes and unscoped reads: the tags
// binding a name, its script blocks, its expression tags and its `#expr#`
// interpolations, as ImplicitScopeChecker's file-wide mode does. The result is
// cached on fc so multiple scope rules share one pass per file. Callers must
// treat the returned value as read-only.
func analyzeCFMScope(fc *FileContext) *funcScopeAnalysis {
	fc.cfmScopeOnce.Do(func() {
		fc.cfmScope = computeCFMScope(fc)
	})

	return fc.cfmScope
}

func computeCFMScope(fc *FileContext) *funcScopeAnalysis {
	src := fc.Text()
	a := &funcScopeAnalysis{
		tokens:      &fc.tokens,
		tagPrefixes: importedTagPrefixes(fc, src),
		params:      make(map[string]bool),
		vars:        make(map[string]int),
		localAssign: make(map[string]bool),
		locals:      newScopedNames(nil),
		argAssign:   make(map[string]bool),
		catchVars:   make(map[string]bool),
		argScoped:   make(map[string]bool),
	}

	// Collect tag-bound variables (<cfparam name>, <cfquery name>, <cfloop index/item>, <cfldap name>, etc.).
	cfmBindTags := append([]string{"cfparam"}, outputBindingTagNames...)
	for _, tag := range fc.Tags(cfmBindTags...) {
		if tag.Close {
			continue
		}

		if strings.EqualFold(tag.Name, "cfparam") {
			if name, ok := tag.Attr("name"); ok {
				recordOutputVarName(name, tag.Start, a)
			}

			continue
		}

		for attr := range scriptTagOutputAttrs[strings.ToLower(tag.Name)] {
			if val, ok := tag.Attr(attr); ok {
				recordOutputVarName(val, tag.Start, a)
			}
		}
	}

	collectCustomTagReturnVars(src, 0, func(val string, off int) {
		recordOutputVarName(val, off, a)
	})

	recordListLoopWrites(fc, a)
	recordVariablesWrites(fc, a)

	cfoutputDepth := 0

	for _, r := range fc.Regions() {
		if r.Kind == parser.RegionScript {
			scanScriptBodyScope(r.Text, r.Offset, a)

			continue
		}

		// Scan expression tags (<cfset>, <cfif>, <cfelseif>, <cfreturn>).
		for _, tag := range parser.CFTags(r.Text, "cfset", "cfif", "cfelseif", "cfreturn") {
			if tag.Close {
				continue
			}

			txt := tag.Text()
			if len(txt) <= len(tag.Name)+2 {
				continue
			}

			innerStart := len(tag.Name) + 1
			scanScriptBodyScope(txt[innerStart:len(txt)-1], r.Offset+tag.Start+innerStart, a)
		}

		// Scan `#expr#` interpolations only inside `<cfoutput>` blocks and
		// CF tag attributes (never in raw HTML outside `<cfoutput>`).
		scanTagHashesForScope(r.Text, r.Offset, &cfoutputDepth, a)
	}

	slices.SortStableFunc(a.implicitReads, func(x, y identUse) int { return cmp.Compare(x.offset, y.offset) })

	return a
}

// checkCFMImplicitScope matches ImplicitScopeChecker's file-wide mode for .cfm
// templates: scans script blocks, expression tags, and #...# interpolations in
// the template and flags single-identifier reads never established in the file.
// With a workspace resolver it also counts the names a custom tag the template
// calls sets in its caller, the names a template it includes sets (from the
// include on), and the names a template including this one sets.
// collectionNames are the strings in the file's attributeCollection attributes:
// `<cfquery attributeCollection="#attrs( name='rs' )#">` may set rs.
func collectionNames(fc *FileContext) map[string]bool {
	names := map[string]bool{}

	for _, tag := range fc.Tags(outputBindingTagNames...) {
		value, ok := tag.Attr("attributecollection")
		if !ok {
			continue
		}

		sc := parser.NewSourceScanner(strings.Trim(value, "#"))
		for t := sc.NextSkipComments(); t.Kind != parser.TokEOF; t = sc.NextSkipComments() {
			if t.Kind == parser.TokString {
				names[strings.ToLower(unquoteCFMLString(t.Value))] = true
			}
		}
	}

	return names
}

func checkCFMImplicitScope(fc *FileContext, compVars map[string]bool, loops queryLoopSet) []report.Issue {
	a := analyzeCFMScope(fc)

	allWrites := slices.Concat(a.bareWrites, callerWrites(fc), fileIncludedWrites(fc))

	fromIncluders := includerWrites(fc)

	firstWrite := firstWriteOffsets(allWrites)
	bodies := fc.functionBodies()

	var out []report.Issue

	reported := map[string]bool{}

	for _, u := range a.implicitReads {
		low := strings.ToLower(u.name)
		if reported[low] || a.params[low] || a.locals.declaredAt(low, u.offset) || a.boundAt(low, u.offset) || compVars[low] || fromIncluders[low] || loops.column(u.offset, low) {
			continue
		}

		// A function runs when it is called, not where it is written, so a
		// read in a template's function is established by a page write
		// anywhere in the template, after the function as well as before.
		if wOff, ok := firstWrite[low]; ok && (wOff <= u.offset || bodies.inBody(u.offset)) {
			continue
		}

		reported[low] = true

		// CFLint's message, word for word.
		msg := fmt.Sprintf("Variable %s referenced maybe implicit scope.", u.name)
		out = append(out, fc.IssueAt(u.offset, msg, u.name))
	}

	return out
}

// parseHashIdent extracts the variable name from `#fields#` or
// `#variables.fields#`.
func parseHashIdent(s string) (string, bool) {
	if len(s) < 3 || s[0] != '#' || s[len(s)-1] != '#' {
		return "", false
	}

	inner := strings.TrimSpace(s[1 : len(s)-1])

	scope, name, ok := parseScopedVarExpr(inner)
	if !ok || (scope != "" && scope != "variables") {
		return "", false
	}

	return name, true
}

// hasKeyedVariablesWrite reports whether body contains `variables[key] =`
// (case-insensitive) where key is an identifier.
func hasKeyedVariablesWrite(body, key string) bool {
	if key == "" {
		return false
	}

	for pos := 0; pos < len(body); {
		i := parser.IndexFoldFrom(body, "variables", pos)
		if i < 0 {
			return false
		}

		pos = i + 1
		if !lex.AtWordBoundary(body, i) {
			continue
		}

		j := lex.SkipRegexpSpace(body, i+len("variables"))
		if j >= len(body) || body[j] != '[' {
			continue
		}

		j = lex.SkipRegexpSpace(body, j+1)

		end, ok := lex.ScanWord(body, j)
		if !ok || !strings.EqualFold(body[j:end], key) {
			continue
		}

		j = lex.SkipRegexpSpace(body, end)
		if j >= len(body) || body[j] != ']' {
			continue
		}

		j = lex.SkipRegexpSpace(body, j+1)
		if j < len(body) && body[j] == '=' {
			return true
		}
	}

	return false
}

// variablesWrites finds writes through the variables scope:
// `variables.x =`, `variables["x"] =`, `variables['x'] =` or `variables[key] =`.
// Each entry has the submatch-index layout [start, end, dotS, dotE, dqS, dqE,
// sqS, sqE, keyS, keyE] starting at `variables`. The character after `=` is
// checked by the caller, so `==` is not a write.
func variablesWrites(s string) [][]int {
	var out [][]int

	for pos, last := 0, 0; pos < len(s); {
		i := parser.IndexFoldFrom(s, "variables", pos)
		if i < 0 {
			return out
		}

		pos = i + 1

		// The byte before must not belong to an earlier match, and must not
		// be a word character or `.`, unless `variables` starts the text.
		if i > 0 {
			prev := s[i-1]
			if i <= last || lex.IsWord(prev) || prev == '.' {
				continue
			}
		}

		j := lex.SkipRegexpSpace(s, i+len("variables"))
		if j >= len(s) {
			continue
		}

		dotS, dotE := -1, -1
		dqS, dqE := -1, -1
		sqS, sqE := -1, -1
		keyS, keyE := -1, -1

		switch s[j] {
		case '.':
			k := lex.SkipRegexpSpace(s, j+1)

			end, ok := lex.ScanWord(s, k)
			if !ok {
				continue
			}

			dotS, dotE = k, end
			j = end
		case '[':
			k := lex.SkipRegexpSpace(s, j+1)
			if k >= len(s) {
				continue
			}

			switch s[k] {
			case '"', '\'':
				q := s[k]

				end, ok := lex.ScanWord(s, k+1)
				if !ok || end >= len(s) || s[end] != q {
					continue
				}

				if q == '"' {
					dqS, dqE = k+1, end
				} else {
					sqS, sqE = k+1, end
				}

				k = end + 1
			default:
				end, ok := lex.ScanWord(s, k)
				if !ok {
					continue
				}

				keyS, keyE = k, end
				k = end
			}

			k = lex.SkipRegexpSpace(s, k)
			if k >= len(s) || s[k] != ']' {
				continue
			}

			j = k + 1
		default:
			continue
		}

		j = lex.SkipRegexpSpace(s, j)
		if j >= len(s) || s[j] != '=' {
			continue
		}

		end := j + 1
		out = append(out, []int{i, end, dotS, dotE, dqS, dqE, sqS, sqE, keyS, keyE})
		pos, last = end, end
	}

	return out
}

// isVarAssignLeftBoundary reports whether s[:i] ends with a valid left
// boundary for `(?:^|[^\w.])(?:variables\s*\.\s*)?` before a variable name at i.
func isVarAssignLeftBoundary(s string, i int) bool {
	if i == 0 {
		return true
	}

	prev := s[i-1]
	if !lex.IsWord(prev) && prev != '.' {
		return true
	}

	// Check for `(?:^|[^\w.])variables\s*\.\s*`.
	j := i
	for j > 0 && lex.IsRegexpSpace(s[j-1]) {
		j--
	}

	if j == 0 || s[j-1] != '.' {
		return false
	}

	j--
	for j > 0 && lex.IsRegexpSpace(s[j-1]) {
		j--
	}

	const kw = "variables"
	if j < len(kw) || !strings.EqualFold(s[j-len(kw):j], kw) {
		return false
	}

	k := j - len(kw)

	return k == 0 || (!lex.IsWord(s[k-1]) && s[k-1] != '.')
}

// literalAssignmentsMasked returns the string literals already-comment-blanked
// text assigns to name, page wide: `<cfset name = "a,b">`, `variables.name = 'a';`.
// A value holding #...# is not a literal and is left out.
func literalAssignmentsMasked(masked, name string) []string {
	if name == "" {
		return nil
	}

	var out []string

	for pos := 0; pos < len(masked); {
		i := parser.IndexFoldFrom(masked, name, pos)
		if i < 0 {
			break
		}

		pos = i + 1
		if !isVarAssignLeftBoundary(masked, i) {
			continue
		}

		j := lex.SkipRegexpSpace(masked, i+len(name))
		if j >= len(masked) || masked[j] != '=' {
			continue
		}

		j = lex.SkipRegexpSpace(masked, j+1)
		if j >= len(masked) || !lex.IsQuote(masked[j]) {
			continue
		}

		q := masked[j]

		k := j + 1
		for k < len(masked) && masked[k] != q && masked[k] != '#' {
			k++
		}

		if k >= len(masked) || masked[k] != q {
			continue
		}

		out = append(out, masked[j+1:k])
		pos = k + 1
	}

	return out
}

// recordVariablesWrites records the names a template writes through the
// variables scope, where it writes them: `<cfset VARIABLES.x = ...>` sets the
// x the page then reads unscoped, as `x = ...` does. A computed key counts
// for each literal the page assigns it (`<cfset key = "x">` ...
// `VARIABLES[key] = ...`). Writes inside a <cffunction> are left out: they
// run only when it is called.
func recordVariablesWrites(fc *FileContext, a *funcScopeAnalysis) {
	src := fc.Text()
	if parser.IndexFold(src, "variables") < 0 {
		return
	}

	masked := fc.BlankedText()

	var funcs [][2]int

	var open []int

	for _, tag := range fc.Tags("cffunction") {
		switch {
		case !tag.Close:
			open = append(open, tag.End)
		case len(open) > 0:
			funcs = append(funcs, [2]int{open[len(open)-1], tag.Start})
			open = open[:len(open)-1]
		}
	}

	for _, m := range variablesWrites(masked) {
		if end := m[1]; end < len(masked) && masked[end] == '=' {
			continue
		}

		offset := m[1] - 1
		if offsetInAnyRange(offset, funcs) {
			continue
		}

		var names []string

		switch {
		case m[2] >= 0:
			names = []string{masked[m[2]:m[3]]}
		case m[4] >= 0:
			names = []string{masked[m[4]:m[5]]}
		case m[6] >= 0:
			names = []string{masked[m[6]:m[7]]}
		default:
			for _, v := range literalAssignmentsMasked(masked, masked[m[8]:m[9]]) {
				if v = strings.TrimSpace(v); lex.IsWordIdent(v) {
					names = append(names, v)
				}
			}
		}

		for _, n := range names {
			a.bareWrites = append(a.bareWrites, identUse{name: n, offset: offset})
		}
	}
}

// recordListLoopWrites records, as writes where the loop starts, the names a
// <cfloop list="a,b,c" index="i"> over a literal list sets through
// `VARIABLES[i] = ...` in its body: a custom tag copying its saved settings
// into variables (`<cfset VARIABLES[i] = ATTRIBUTES.config[i]>`) sets every
// name in the list, and a literal list always runs.
func recordListLoopWrites(fc *FileContext, a *funcScopeAnalysis) {
	src := fc.Text()
	if parser.IndexFold(src, "variables[") < 0 {
		return
	}

	masked := fc.BlankedText()

	var stack []parser.CFTag

	for _, tag := range fc.Tags("cfloop") {
		if !tag.Close {
			stack = append(stack, tag)

			continue
		}

		if len(stack) == 0 {
			continue
		}

		open := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		list, okList := open.Attr("list")
		index, okIndex := open.Attr("index")

		// A list held in a variable the page sets from literals
		// (`<cfset fields = "a,b">` ... list="#fields#") runs over those.
		if name, ok := parseHashIdent(strings.TrimSpace(list)); ok {
			list = strings.Join(literalAssignmentsMasked(masked, name), ",")
		}

		if !okList || !okIndex || strings.Contains(list, "#") || strings.TrimSpace(list) == "" {
			continue
		}

		delims := ","
		if d, ok := open.Attr("delimiters"); ok && d != "" {
			delims = d
		}

		if !hasKeyedVariablesWrite(masked[open.End:tag.Start], strings.TrimSpace(index)) {
			continue
		}

		for _, item := range strings.FieldsFunc(list, func(r rune) bool { return strings.ContainsRune(delims, r) }) {
			if item = strings.TrimSpace(item); lex.IsWordIdent(item) {
				a.bareWrites = append(a.bareWrites, identUse{name: item, offset: open.Start})
			}
		}
	}
}

// importedTagPrefixes are the custom tag prefixes src imports with
// <cfimport prefix="x">, and those the workspace config names.
func importedTagPrefixes(fc *FileContext, src string) map[string]bool {
	out := map[string]bool{}

	for _, tag := range parser.CFTags(src, "cfimport") {
		if p, ok := tag.Attr("prefix"); ok && strings.TrimSpace(p) != "" && !tag.Close {
			out[strings.ToLower(strings.TrimSpace(p))] = true
		}
	}

	if fc.Resolver != nil {
		for _, p := range fc.Resolver.CustomTagPrefixes() {
			if p = strings.ToLower(strings.TrimSpace(p)); p != "" {
				out[p] = true
			}
		}
	}

	return out
}

// firstWriteOffsets returns the earliest byte offset at which each lowercased
// variable name is assigned.
func firstWriteOffsets(writes []identUse) map[string]int {
	first := make(map[string]int, len(writes))
	for _, w := range writes {
		low := strings.ToLower(w.name)
		if prev, ok := first[low]; !ok || w.offset < prev {
			first[low] = w.offset
		}
	}

	return first
}

func scanTagHashesForScope(text string, baseOffset int, cfoutputDepth *int, a *funcScopeAnalysis) {
	for i := 0; i < len(text); {
		if strings.HasPrefix(text[i:], "<!---") {
			i = parser.SkipCFMLComment(text, i)

			continue
		}

		if text[i] == '<' {
			if next, handled := scanCFTagForScope(text, i, baseOffset, cfoutputDepth, a); handled {
				i = next

				continue
			}
		}

		if *cfoutputDepth <= 0 || text[i] != '#' {
			i++

			continue
		}

		if i+1 < len(text) && text[i+1] == '#' {
			i += 2

			continue
		}

		end, _ := parser.HashExprEnd(text, i)
		if end < 0 {
			return
		}

		expr := text[i+1 : end]
		if strings.TrimSpace(expr) != "" {
			scanScriptBodyScope(expr, baseOffset+i+1, a)
		}

		i = end + 1
	}
}

// scanCFTagForScope handles a `<cf...>` or `</cf...>` tag starting at pos:
// updates cfoutputDepth for `<cfoutput>` / `</cfoutput>` and scans `#expr#`
// interpolations inside opening CF tag attributes (skipping `<cfset>`, `<cfif>`,
// `<cfelseif>`, `<cfreturn>` which are already scanned as expressions).
func scanCFTagForScope(text string, pos, baseOffset int, cfoutputDepth *int, a *funcScopeAnalysis) (int, bool) {
	j := pos + 1
	closing := false

	if j < len(text) && text[j] == '/' {
		closing = true
		j++
	}

	if j+2 > len(text) || !strings.EqualFold(text[j:j+2], "cf") {
		return scanCustomTagForScope(text, pos, j, closing, baseOffset, a)
	}

	nameStart := j
	for j < len(text) && (isIdentChar(text[j]) || (text[j] >= 'A' && text[j] <= 'Z') || text[j] == '_') {
		j++
	}

	tagName := strings.ToLower(text[nameStart:j])
	end := tagCloseOffset(text, j)

	if closing {
		if tagName == "cfoutput" && *cfoutputDepth > 0 {
			*cfoutputDepth--
		}

		return end, true
	}

	selfClosing := end >= 2 && text[end-2] == '/'
	if tagName == "cfoutput" && !selfClosing {
		*cfoutputDepth++
	}

	if tagName != "cfset" && tagName != "cfif" && tagName != "cfelseif" && tagName != "cfreturn" && end > j {
		attrEnd := end
		if text[end-1] == '>' {
			attrEnd--
		}

		attrText := parser.BlankCFMLComments(text[j:attrEnd])

		// A loop's condition is an expression, hashes or none.
		if from, to := parser.LoopConditionValue(text[pos:attrEnd]); from >= j-pos {
			from, to = from-(j-pos), to-(j-pos)
			scanScriptBodyScope(attrText[from:to], baseOffset+j+from, a)

			attrText = attrText[:from] + strings.Repeat(" ", to-from) + attrText[to:]
		}

		if strings.ContainsRune(attrText, '#') {
			scanHashExprsInRange(attrText, baseOffset+j, a)
		}
	}

	return end, true
}

// scanCustomTagForScope reads the #...# in the attributes of a custom tag
// whose prefix the template imports (<container:form action="#x#">), and
// reports whether the tag at pos was one. j is just past the '<' (and '/').
func scanCustomTagForScope(text string, pos, j int, closing bool, baseOffset int, a *funcScopeAnalysis) (int, bool) {
	if len(a.tagPrefixes) == 0 {
		return pos, false
	}

	k := j
	for k < len(text) && (isIdentChar(text[k]) || (text[k] >= 'A' && text[k] <= 'Z')) {
		k++
	}

	if k == j || k >= len(text) || text[k] != ':' || !a.tagPrefixes[strings.ToLower(text[j:k])] {
		return pos, false
	}

	end := tagCloseOffset(text, k)
	if closing || end <= k {
		return end, true
	}

	attrEnd := end
	if text[end-1] == '>' {
		attrEnd--
	}

	// A commented-out attribute (`<!--- value="#x#" --->`) is not code.
	if attrText := parser.BlankCFMLComments(text[k:attrEnd]); strings.ContainsRune(attrText, '#') {
		scanHashExprsInRange(attrText, baseOffset+k, a)
	}

	return end, true
}

// tagCloseOffset is the offset just past the '>' ending the tag text holds from
// start, or the end of text when it is never closed.
func tagCloseOffset(text string, start int) int {
	if at := findMarkupTagEnd(text, start); at >= 0 {
		return at + 1
	}

	return len(text)
}

func scanHashExprsInRange(text string, baseOffset int, a *funcScopeAnalysis) {
	for i := 0; i < len(text); {
		if text[i] != '#' {
			i++

			continue
		}

		if i+1 < len(text) && text[i+1] == '#' {
			i += 2

			continue
		}

		end, _ := parser.HashExprEnd(text, i)
		if end < 0 {
			return
		}

		expr := text[i+1 : end]
		if strings.TrimSpace(expr) != "" {
			scanScriptBodyScope(expr, baseOffset+i+1, a)
		}

		i = end + 1
	}
}

// queryLoopSpans returns the body byte ranges [openEnd, closeStart) of every
// `<cfloop query="...">...</cfloop>` and `<cfoutput query="...">...</cfoutput>`
// in src. Inside these spans, unscoped identifiers resolve to query columns and
// should not trigger IMPLICIT_SCOPE.
func queryLoopSpans(src string) [][2]int {
	if parser.IndexFold(src, "query") < 0 {
		return nil
	}

	type frame struct {
		openEnd int
		isQuery bool
	}

	var (
		loopStack []frame
		outStack  []frame
		spans     [][2]int
	)

	for _, tag := range parser.CFTags(src, "cfloop", "cfoutput") {
		stack := &loopStack
		if tag.Name == "cfoutput" {
			stack = &outStack
		}

		if tag.Close {
			if n := len(*stack); n > 0 {
				top := (*stack)[n-1]
				*stack = (*stack)[:n-1]

				if top.isQuery && tag.Start > top.openEnd {
					spans = append(spans, [2]int{top.openEnd, tag.Start})
				}
			}

			continue
		}

		if strings.HasSuffix(strings.TrimSpace(tag.Text()), "/>") {
			continue
		}

		_, hasQuery := tag.Attr("query")
		*stack = append(*stack, frame{openEnd: tag.End, isQuery: hasQuery})
	}

	if len(spans) > 1 {
		slices.SortFunc(spans, func(a, b [2]int) int {
			if a[0] != b[0] {
				return cmp.Compare(a[0], b[0])
			}

			return cmp.Compare(a[1], b[1])
		})

		merged := spans[:1]
		for _, s := range spans[1:] {
			last := &merged[len(merged)-1]
			if s[0] <= last[1] {
				if s[1] > last[1] {
					last[1] = s[1]
				}
			} else {
				merged = append(merged, s)
			}
		}

		spans = merged
	}

	return spans
}

// offsetInAnyRange reports whether off falls inside any sorted, non-overlapping
// [start, end) range in O(log R) time.
func offsetInAnyRange(off int, ranges [][2]int) bool {
	lo, hi := 0, len(ranges)
	for lo < hi {
		mid := lo + (hi-lo)/2
		if ranges[mid][0] <= off {
			lo = mid + 1
		} else {
			hi = mid
		}
	}

	if lo == 0 {
		return false
	}

	return off < ranges[lo-1][1]
}

// collectComponentVars collects declared component properties (`property foo;`,
// `property name="foo";`, `<cfproperty name="foo">`), pseudo-constructor
// variables in `.cfc` files, and `variables.<name>` references across script
// blocks and `<cfset>` tags so component fields are not flagged as
// IMPLICIT_SCOPE (matching ImplicitScopeChecker).
func collectComponentVars(fc *FileContext) map[string]bool {
	vars := map[string]bool{}
	src := fc.Text()

	if strings.EqualFold(filepath.Ext(fc.Path), ".cfc") {
		for _, v := range fc.ParseResult().AllVars() {
			if v.FuncStart < 0 && v.Scope == parser.ScopeVariables {
				vars[strings.ToLower(v.Name)] = true
			}
		}
	}

	for _, tag := range parser.CFTags(src, "cfproperty") {
		if !tag.Close {
			if name, ok := tag.Attr("name"); ok && name != "" {
				vars[strings.ToLower(strings.TrimSpace(name))] = true
			}
		}
	}

	scanVarsInText := func(text string) {
		sc := parser.NewSourceScanner(text)

		var prev2, prev parser.Token

		cur := sc.NextSkipComments()
		for cur.Kind != parser.TokEOF {
			next := sc.NextSkipComments()

			// `variables.<name>` (matches ImplicitScopeChecker.variableScopedVariables)
			if cur.Kind == parser.TokIdent && prev.Kind == parser.TokDot &&
				prev2.Kind == parser.TokIdent && strings.EqualFold(prev2.Value, "variables") {
				vars[strings.ToLower(cur.Value)] = true
			}

			// Script `property [type] name;` or `property name="foo" ...;`
			if cur.Kind == parser.TokIdent && strings.EqualFold(cur.Value, "property") && prev.Kind != parser.TokDot {
				collectScriptPropertyName(next, sc, vars)

				prev2 = prev
				prev = cur
				cur = sc.NextSkipComments()

				continue
			}

			prev2 = prev
			prev = cur
			cur = next
		}
	}

	for _, r := range fc.Regions() {
		if r.Kind == parser.RegionScript {
			scanVarsInText(r.Text)
		}
	}

	for _, tag := range parser.CFTags(src, "cfset", "cfif", "cfelseif", "cfreturn") {
		if tag.Close || tag.Name != "cfset" {
			continue
		}

		txt := tag.Text()
		if len(txt) <= len(tag.Name)+2 {
			continue
		}

		scanVarsInText(txt[len(tag.Name)+1 : len(txt)-1])
	}

	return vars
}

func collectScriptPropertyName(first parser.Token, sc *parser.Scanner, dst map[string]bool) {
	var head []parser.Token

	for t := first; t.Kind != parser.TokEOF && t.Kind != parser.TokSemicolon && t.Kind != parser.TokLBrace; t = sc.NextSkipComments() {
		if t.Kind == parser.TokIdent && strings.EqualFold(t.Value, "name") {
			if eq := sc.NextSkipComments(); eq.Kind == parser.TokEquals {
				if val := sc.NextSkipComments(); val.Kind == parser.TokString && len(val.Value) >= 2 {
					dst[strings.ToLower(strings.TrimSpace(val.Value[1:len(val.Value)-1]))] = true

					return
				}
			}

			continue
		}

		if t.Kind == parser.TokEquals {
			break
		}

		head = append(head, t)
	}

	if len(head) > 0 {
		last := head[len(head)-1]
		if last.Kind == parser.TokIdent {
			dst[strings.ToLower(last.Value)] = true
		}
	}
}

// collectCustomTagReturnVars scans text in a single pass for custom tags
// (`<prefix:name ...>`, `<cf_name ...>`) and `<cfmodule ...>` carrying a
// `returnVariable="..."` attribute (matching CFLint's CFMLTagInfo), invoking
// onVar with the attribute value and absolute byte offset of the tag.
func collectCustomTagReturnVars(text string, baseOffset int, onVar func(val string, offset int)) {
	for i := 0; i < len(text); {
		if strings.HasPrefix(text[i:], "<!---") {
			i = parser.SkipCFMLComment(text, i)

			continue
		}

		if text[i] != '<' || i+2 >= len(text) || text[i+1] == '/' || text[i+1] == '!' {
			i++

			continue
		}

		nameStart := i + 1
		j := nameStart
		hasColon := false

		for j < len(text) {
			b := text[j]
			if b == ':' {
				hasColon = true
				j++

				continue
			}

			if isIdentChar(b) || (b >= 'A' && b <= 'Z') || b == '-' {
				j++

				continue
			}

			break
		}

		if j == nameStart {
			i++

			continue
		}

		tagName := text[nameStart:j]
		isCustomOrModule := hasColon ||
			strings.EqualFold(tagName, "cfmodule") ||
			(len(tagName) > 3 && strings.EqualFold(tagName[:3], "cf_"))

		end := tagCloseOffset(text, j)
		if isCustomOrModule && end > j {
			attrEnd := end
			if text[end-1] == '>' {
				attrEnd--
			}

			if val, ok := markupTagAttr(text[j:attrEnd], "returnvariable"); ok && val != "" {
				onVar(val, baseOffset+i)
			}
		}

		i = end
	}
}
