package lint

import (
	"cmp"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/parser"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

func init() {
	registerStructureRules(DefaultRegistry)
}

func registerStructureRules(reg *Registry) {
	reg.Register(Rule{
		Code:            "PARSE_ERROR",
		DefaultSeverity: "ERROR",
		Check:           checkParseError,
	})
	reg.Register(Rule{
		Code:            "OUTPUT_ATTR",
		DefaultSeverity: "INFO",
		Check:           checkOutputAttr,
	})
	reg.Register(Rule{
		Code:            "NESTED_CFOUTPUT",
		DefaultSeverity: "WARNING",
		Check:           checkNestedCFOutput,
	})
	reg.Register(Rule{
		Code:            "ARG_TYPE_MISSING",
		DefaultSeverity: "WARNING",
		Check:           checkArgTypeMissing,
	})
	reg.Register(Rule{
		Code:            "FUNCTION_ACCESS_REMOTE",
		DefaultSeverity: "WARNING",
		Check:           checkFunctionAccessRemote,
	})
	reg.Register(Rule{
		Code:            "NO_DEFAULT_INSIDE_SWITCH",
		DefaultSeverity: "WARNING",
		Check:           checkNoDefaultInsideSwitch,
	})
	reg.Register(Rule{
		Code:            "COMPARE_INSTEAD_OF_ASSIGN",
		DefaultSeverity: "WARNING",
		Check:           checkCompareInsteadOfAssign,
	})
	reg.Register(Rule{
		Code:            "SQL_SELECT_STAR",
		DefaultSeverity: "WARNING",
		Check:           checkSQLSelectStar,
	})
	reg.Register(Rule{
		Code:            "GLOBAL_VAR",
		DefaultSeverity: "WARNING",
		Check:           checkGlobalVar,
	})
}

func checkParseError(fc *FileContext) []report.Issue {
	tree := fc.Tree()
	if tree == nil {
		return nil
	}

	root := tree.RootNode()
	if root == nil || !root.HasError() {
		return nil
	}

	var out []report.Issue

	var walk func(n *sitter.Node)

	walk = func(n *sitter.Node) {
		if n.IsError() || n.IsMissing() {
			// ColdFusion accepts a closing </cfsetting> tag even though it is
			// self-closing in the grammar; skip that false positive.
			start, end := int(n.StartByte()), int(n.EndByte())
			if start >= 0 && end <= len(fc.Content) && strings.EqualFold(strings.TrimSpace(string(fc.Content[start:end])), "</cfsetting>") {
				return
			}

			out = append(out, fc.IssueAt(start, "Unable to parse CFML syntax.", ""))

			return
		}

		if !n.HasError() {
			return
		}

		for i := range n.ChildCount() {
			if child := n.Child(i); child != nil {
				walk(child)
			}
		}
	}

	walk(root)

	// A stray control character is the usual cause of an error the grammar
	// places far from it (a NUL in a JavaScript string fails the <script>
	// that holds it), so say where the first one is. Read only now, so a
	// clean file never pays for the scan.
	if hint := lex.StrayControlHint(fc.Content); hint != "" && len(out) > 0 {
		msg := "Unable to parse CFML syntax: " + hint + "."
		for i := range out {
			out[i].Message = msg
			out[i].Locations[0].Message = msg
		}
	}

	return out
}

// checkOutputAttr matches CFLint's OutputParmMissing: flags <cffunction> tags
// that omit the `output` attribute.
func checkOutputAttr(fc *FileContext) []report.Issue {
	src := fc.Text()
	if parser.IndexFold(src, "<cffunction") < 0 {
		return nil
	}

	var out []report.Issue

	for _, r := range fc.Regions() {
		if r.Kind == parser.RegionScript || parser.IndexFold(r.Text, "<cffunction") < 0 {
			continue
		}

		// Collect expression-bearing tags so `<cffunction` inside a `<cfset>`
		// regex string literal is not mistaken for a real `<cffunction>` tag.
		exprTags := parser.CFTags(r.Text, "cfset", "cfif", "cfelseif", "cfreturn")
		exprIdx := 0

		for _, tag := range parser.CFTags(r.Text, "cffunction") {
			if tag.Close {
				continue
			}

			for exprIdx < len(exprTags) && exprTags[exprIdx].End <= tag.Start {
				exprIdx++
			}

			if exprIdx < len(exprTags) && tag.Start > exprTags[exprIdx].Start && tag.Start < exprTags[exprIdx].End {
				continue
			}

			if _, ok := tag.Attr("output"); !ok {
				name, _ := tag.Attr("name")
				if name == "" {
					name = tag.Name
				}

				out = append(out, fc.IssueAt(r.Offset+tag.Start, fmt.Sprintf("<%s> is missing the output attribute.", tag.Name), name))
			}
		}
	}

	return out
}

func checkNestedCFOutput(fc *FileContext) []report.Issue {
	src := fc.Text()
	if parser.IndexFold(src, "<cfoutput") < 0 {
		return nil
	}

	type cfoutputFrame struct {
		hasGroup bool
		hasQuery bool
	}

	var (
		stack []cfoutputFrame
		out   []report.Issue
	)

	anyHasQuery := func() bool {
		for _, f := range stack {
			if f.hasQuery {
				return true
			}
		}

		return false
	}

	for _, tag := range fc.Tags("cfoutput") {
		if tag.Close {
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}

			continue
		}

		_, hasGroup := tag.Attr("group")
		_, hasQuery := tag.Attr("query")

		// Matching CFLint's NestedCFOutput: only flag when the immediate parent
		// <cfoutput> has no `group` attribute AND some enclosing <cfoutput> has
		// a `query` attribute. Plain <cfoutput><cfoutput> nesting is valid CFML.
		if len(stack) > 0 && !stack[len(stack)-1].hasGroup && anyHasQuery() {
			out = append(out, fc.IssueAt(tag.Start, "Nested <cfoutput> without group attribute.", "cfoutput"))
		}

		if !strings.HasSuffix(strings.TrimSpace(tag.Text()), "/>") {
			stack = append(stack, cfoutputFrame{hasGroup: hasGroup, hasQuery: hasQuery})
		}
	}

	return out
}

func checkArgTypeMissing(fc *FileContext) []report.Issue {
	var out []report.Issue

	// Tag form: <cfargument name="x"> without type="...".
	for _, tag := range fc.Tags("cfargument") {
		if tag.Close {
			continue
		}

		if _, ok := tag.Attr("type"); !ok {
			name, _ := tag.Attr("name")
			out = append(out, issueInFunc(fc, tag.Start, fmt.Sprintf("Argument %s is missing a type.", name), name, fc.functionBodies().nameAt(tag.Start)))
		}
	}

	// Script form: function f(a, required b) -> untyped parameters.
	for _, r := range fc.Regions() {
		if r.Kind != parser.RegionScript {
			continue
		}

		out = append(out, checkScriptArgTypes(fc, r.Text, r.Offset)...)
	}

	return out
}

func checkScriptArgTypes(fc *FileContext, text string, baseOffset int) []report.Issue {
	sc := parser.NewSourceScanner(text)

	var out []report.Issue

	for cur := sc.NextSkipComments(); cur.Kind != parser.TokEOF; cur = sc.NextSkipComments() {
		if cur.Kind != parser.TokIdent || !strings.EqualFold(cur.Value, "function") {
			continue
		}

		next := sc.NextSkipComments()
		if next.Kind != parser.TokIdent {
			continue // skip anonymous closures `function(...)` to match CFLint's ArgTypeChecker
		}

		if lp := sc.NextSkipComments(); lp.Kind != parser.TokLParen {
			continue
		}

		// Parse comma-separated parameters inside `(...)`.
		var paramTokens []parser.Token

		depth := 1
		flushParam := func() {
			if len(paramTokens) == 0 {
				return
			}

			// Strip leading `required` modifier (only when followed by another
			// identifier, not when the parameter itself is named `required = ...`)
			// and anything from `=` onward.
			var head []parser.Token

			for i, pt := range paramTokens {
				if pt.Kind == parser.TokEquals {
					break
				}

				if len(head) == 0 && pt.Kind == parser.TokIdent && strings.EqualFold(pt.Value, "required") &&
					i+1 < len(paramTokens) && paramTokens[i+1].Kind != parser.TokEquals {
					continue
				}

				head = append(head, pt)
			}

			// Only one identifier means untyped (`a` or `required a`); 2+ tokens means typed (`string a` or `models.User a`).
			if len(head) == 1 && head[0].Kind == parser.TokIdent {
				off := baseOffset + cur.Offset
				out = append(out, issueInFunc(fc, off, fmt.Sprintf("Argument %s is missing a type.", head[0].Value), head[0].Value, fc.functionBodies().nameAt(off)))
			}

			paramTokens = paramTokens[:0]
		}

		for depth > 0 {
			t := sc.NextSkipComments()
			if t.Kind == parser.TokEOF {
				break
			}

			switch t.Kind {
			case parser.TokLParen, parser.TokLBracket, parser.TokLBrace:
				depth++

				paramTokens = append(paramTokens, t)
			case parser.TokRParen, parser.TokRBracket, parser.TokRBrace:
				depth--
				if depth == 0 {
					flushParam()
				} else {
					paramTokens = append(paramTokens, t)
				}
			case parser.TokComma:
				if depth == 1 {
					flushParam()
				} else {
					paramTokens = append(paramTokens, t)
				}
			default:
				paramTokens = append(paramTokens, t)
			}
		}
	}

	return out
}

func checkFunctionAccessRemote(fc *FileContext) []report.Issue {
	var out []report.Issue

	for _, tag := range fc.Tags("cffunction") {
		if tag.Close {
			continue
		}

		if access, ok := tag.Attr("access"); ok && strings.EqualFold(strings.TrimSpace(access), "remote") {
			name, _ := tag.Attr("name")
			out = append(out, fc.IssueAt(tag.Start, fmt.Sprintf("Function %s has remote access.", name), name))
		}
	}

	for _, r := range fc.Regions() {
		if r.Kind != parser.RegionScript || parser.IndexFold(r.Text, "remote") < 0 {
			continue
		}

		sc := parser.NewSourceScanner(r.Text)

		for cur := sc.NextSkipComments(); cur.Kind != parser.TokEOF; cur = sc.NextSkipComments() {
			if cur.Kind != parser.TokIdent || !strings.EqualFold(cur.Value, "remote") {
				continue
			}

			// Look ahead up to 3 tokens for `function` (e.g. `remote string function foo` or `remote function foo`).
			for range 3 {
				t := sc.NextSkipComments()
				if t.Kind == parser.TokEOF || t.Kind == parser.TokSemicolon || t.Kind == parser.TokLBrace {
					break
				}

				if t.Kind == parser.TokIdent && strings.EqualFold(t.Value, "function") {
					nameTok := sc.NextSkipComments()
					name := nameTok.Value

					out = append(out, fc.IssueAt(r.Offset+cur.Offset, fmt.Sprintf("Function %s has remote access.", name), name))

					break
				}
			}
		}
	}

	return out
}

// noDefaultInsideSwitchMsg is CFLint's message for NO_DEFAULT_INSIDE_SWITCH,
// word for word, so a report or baseline reads the same from either engine.
const noDefaultInsideSwitchMsg = "Not having a Default statement defined for a switch could pose potential issues."

func checkNoDefaultInsideSwitch(fc *FileContext) []report.Issue {
	src := fc.Text()

	var out []report.Issue

	// Tag form: <cfswitch> ... </cfswitch> without <cfdefaultcase>.
	if parser.IndexFold(src, "<cfswitch") >= 0 {
		type swFrame struct {
			offset     int
			hasDefault bool
		}

		var stack []swFrame

		for _, tag := range fc.Tags("cfswitch", "cfdefaultcase") {
			switch tag.Name {
			case "cfswitch":
				if !tag.Close {
					stack = append(stack, swFrame{offset: tag.Start})
				} else if len(stack) > 0 {
					top := stack[len(stack)-1]
					stack = stack[:len(stack)-1]

					if !top.hasDefault {
						out = append(out, fc.IssueAt(top.offset, noDefaultInsideSwitchMsg, "cfswitch"))
					}
				}
			case "cfdefaultcase":
				if !tag.Close && len(stack) > 0 {
					stack[len(stack)-1].hasDefault = true
				}
			}
		}
	}

	// Script form: `switch (...) { ... }` without `default:`.
	for _, r := range fc.Regions() {
		if r.Kind != parser.RegionScript || parser.IndexFold(r.Text, "switch") < 0 {
			continue
		}

		out = append(out, checkScriptSwitchDefault(fc, r.Text, r.Offset)...)
	}

	return out
}

func checkScriptSwitchDefault(fc *FileContext, text string, baseOffset int) []report.Issue {
	sc := parser.NewSourceScanner(text)

	var toks []parser.Token
	for t := sc.NextSkipComments(); t.Kind != parser.TokEOF; t = sc.NextSkipComments() {
		toks = append(toks, t)
	}

	type switchFrame struct {
		offset     int
		braceDepth int
		hasDefault bool
	}

	// Precompute matching ')' for every '(' in O(T) so switch(expr) { ... }
	// locates its body '{' without skipping tokens inside the header expression
	// or getting wedged on an unclosed '('.
	matchRParen := make([]int, len(toks))
	for i := range matchRParen {
		matchRParen[i] = -1
	}

	var lpStack []int

	for i, tok := range toks {
		switch tok.Kind {
		case parser.TokLParen:
			lpStack = append(lpStack, i)
		case parser.TokRParen:
			if len(lpStack) > 0 {
				open := lpStack[len(lpStack)-1]
				lpStack = lpStack[:len(lpStack)-1]
				matchRParen[open] = i
			}
		default:
		}
	}

	switchBodyStart := make(map[int]int)

	for i, tok := range toks {
		if tok.Kind == parser.TokIdent && strings.EqualFold(tok.Value, "switch") &&
			(i == 0 || toks[i-1].Kind != parser.TokDot) &&
			i+1 < len(toks) && toks[i+1].Kind == parser.TokLParen {
			rp := matchRParen[i+1]
			if rp >= 0 && rp+1 < len(toks) && toks[rp+1].Kind == parser.TokLBrace {
				switchBodyStart[rp+1] = tok.Offset
			}
		}
	}

	var (
		out   []report.Issue
		stack []switchFrame
		brace int
	)

	for i, cur := range toks {
		switch cur.Kind {
		case parser.TokIdent:
			if len(stack) > 0 && brace == stack[len(stack)-1].braceDepth &&
				strings.EqualFold(cur.Value, "default") &&
				i+1 < len(toks) && toks[i+1].Kind == parser.TokColon {
				stack[len(stack)-1].hasDefault = true
			}
		case parser.TokLBrace:
			brace++

			if off, ok := switchBodyStart[i]; ok {
				stack = append(stack, switchFrame{offset: off, braceDepth: brace})
			}
		case parser.TokRBrace:
			if len(stack) > 0 && brace == stack[len(stack)-1].braceDepth {
				top := stack[len(stack)-1]
				stack = stack[:len(stack)-1]

				if !top.hasDefault {
					out = append(out, fc.IssueAt(baseOffset+top.offset, noDefaultInsideSwitchMsg, "switch"))
				}
			}

			if brace > 0 {
				brace--
			}
		default:
		}
	}

	for _, top := range stack {
		if !top.hasDefault {
			out = append(out, fc.IssueAt(baseOffset+top.offset, noDefaultInsideSwitchMsg, "switch"))
		}
	}

	return out
}

func checkCompareInsteadOfAssign(fc *FileContext) []report.Issue {
	var out []report.Issue

	for _, r := range fc.Regions() {
		if r.Kind != parser.RegionScript {
			continue
		}

		out = append(out, scanCompareInsteadOfAssign(fc, r.Text, r.Offset)...)
	}

	return out
}

func scanCompareInsteadOfAssign(fc *FileContext, text string, baseOffset int) []report.Issue {
	sc := parser.NewSourceScanner(text)

	var toks []parser.Token
	for t := sc.NextSkipComments(); t.Kind != parser.TokEOF; t = sc.NextSkipComments() {
		toks = append(toks, t)
	}

	var out []report.Issue

	// Split into top-level statements separated by `;`, `{`, `}` at paren/bracket depth 0.
	depth := 0
	stmtStart := 0

	for i, t := range toks {
		switch t.Kind {
		case parser.TokLParen, parser.TokLBracket:
			depth++
		case parser.TokRParen, parser.TokRBracket:
			if depth > 0 {
				depth--
			}
		case parser.TokSemicolon, parser.TokLBrace, parser.TokRBrace:
			if depth == 0 {
				if cmpOff := compareInsteadOfAssignOffset(toks[stmtStart:i]); cmpOff >= 0 {
					out = append(out, fc.IssueAt(baseOffset+cmpOff, "Comparison operator used instead of assignment.", "=="))
				}

				stmtStart = i + 1
			}
		default:
		}
	}

	if cmpOff := compareInsteadOfAssignOffset(toks[stmtStart:]); cmpOff >= 0 {
		out = append(out, fc.IssueAt(baseOffset+cmpOff, "Comparison operator used instead of assignment.", "=="))
	}

	return out
}

func compareInsteadOfAssignOffset(stmt []parser.Token) int {
	if len(stmt) < 3 {
		return -1
	}

	if stmt[0].Kind == parser.TokIdent && isControlOrDeclKeyword(stmt[0].Value) {
		return -1
	}

	d := 0
	cmpOff := -1

	for i := range stmt {
		t := stmt[i]
		switch t.Kind {
		case parser.TokLParen, parser.TokLBracket, parser.TokLBrace:
			d++
		case parser.TokRParen, parser.TokRBracket, parser.TokRBrace:
			d--
		case parser.TokEquals:
			if d != 0 {
				continue
			}

			var prev, next parser.Token
			if i > 0 {
				prev = stmt[i-1]
			}

			if i+1 < len(stmt) {
				next = stmt[i+1]
			}

			if isStandaloneEquals(prev, t, next) {
				// Real assignment statement (e.g. `b1 = x == y;`).
				return -1
			}

			if next.Kind == parser.TokEquals && next.Offset == t.Offset+1 && cmpOff < 0 {
				cmpOff = t.Offset
			}
		case parser.TokColon, parser.TokQuestion:
			if d == 0 {
				// Struct literal key-value entry (`"key" : x == 1 ? a : b`)
				// or ternary expression — not a standalone comparison statement.
				return -1
			}
		case parser.TokIdent:
			if d == 0 && strings.EqualFold(t.Value, "eq") && cmpOff < 0 {
				cmpOff = t.Offset
			}
		default:
		}
	}

	return cmpOff
}

func isControlOrDeclKeyword(s string) bool {
	switch strings.ToLower(s) {
	case "if", "elseif", "else", "while", "for", "switch", "case", "default",
		"return", "var", "function", "component", "interface", "property",
		"import", "throw", "rethrow", "try", "catch", "finally", "break",
		"continue", "param", "lock", "transaction", "savecontent", "include",
		"abort", "exit", "public", "private", "package", "remote", "static", "final":
		return true
	default:
		return false
	}
}

// isStandaloneEquals reports whether tok (`=`) is a bare assignment operator
// rather than part of `==`, `===`, `!=`, `<=`, `>=`, `+=`, `-=`, `*=`, `/=`, `%=`, `&=`.
func isStandaloneEquals(prev, tok, next parser.Token) bool {
	if next.Kind == parser.TokEquals && next.Offset == tok.Offset+1 {
		return false
	}

	if prev.Offset+len(prev.Value) == tok.Offset {
		switch prev.Kind {
		case parser.TokEquals, parser.TokBang, parser.TokLT, parser.TokGT,
			parser.TokPlus, parser.TokMinus, parser.TokStar, parser.TokSlash,
			parser.TokPercent, parser.TokAmpersand:
			return false
		default:
		}
	}

	return true
}

// findSQLSelectStar returns the start offset of the first `SELECT *`,
// `SELECT DISTINCT *`, or `SELECT TOP n *` in s, or -1 if none. CFLint 1.5.17
// reports only the first; clif reports all three on purpose, being select-stars
// alike (.ai/docs/LINT-DECISIONS.md).
func findSQLSelectStar(s string) int {
	for pos := 0; pos < len(s); {
		i := parser.IndexFoldFrom(s, "select", pos)
		if i < 0 {
			return -1
		}

		pos = i + 1
		if !lex.AtWordBoundary(s, i) {
			continue
		}

		j := i + len("select")
		if j >= len(s) || !lex.IsRegexpSpace(s[j]) {
			continue
		}

		j = lex.SkipRegexpSpace(s, j)

		// Optional DISTINCT <space>.
		if end, ok := lex.MatchWordFoldAt(s, j, "distinct"); ok && end < len(s) && lex.IsRegexpSpace(s[end]) {
			j = lex.SkipRegexpSpace(s, end)
		}

		// Optional TOP <space> <digits> <space>.
		if end, ok := lex.MatchWordFoldAt(s, j, "top"); ok && end < len(s) && lex.IsRegexpSpace(s[end]) {
			k := lex.SkipRegexpSpace(s, end)

			d := k
			for d < len(s) && s[d] >= '0' && s[d] <= '9' {
				d++
			}

			if d > k && d < len(s) && lex.IsRegexpSpace(s[d]) {
				j = lex.SkipRegexpSpace(s, d)
			}
		}

		if j < len(s) && s[j] == '*' {
			return i
		}
	}

	return -1
}

func checkSQLSelectStar(fc *FileContext) []report.Issue {
	src := fc.Text()
	if parser.IndexFold(src, "select") < 0 {
		return nil
	}

	var out []report.Issue

	// Tag form: <cfquery> ... </cfquery>
	if parser.IndexFold(src, "<cfquery") >= 0 {
		openEnd := -1

		for _, tag := range fc.Tags("cfquery") {
			if !tag.Close {
				openEnd = tag.End
			} else if openEnd >= 0 {
				body := src[openEnd:tag.Start]
				if off := findSQLSelectStar(body); off >= 0 {
					out = append(out, fc.IssueAt(openEnd+off, "Avoid using SELECT * in queries.", "*"))
				}

				openEnd = -1
			}
		}
	}

	// Script form: string literals inside queryExecute("SELECT * ...")
	for _, r := range fc.Regions() {
		if r.Kind != parser.RegionScript || parser.IndexFold(r.Text, "queryExecute") < 0 {
			continue
		}

		sc := parser.NewSourceScanner(r.Text)

		for cur := sc.NextSkipComments(); cur.Kind != parser.TokEOF; cur = sc.NextSkipComments() {
			if cur.Kind == parser.TokIdent && strings.EqualFold(cur.Value, "queryExecute") {
				if lp := sc.NextSkipComments(); lp.Kind == parser.TokLParen {
					if str := sc.NextSkipComments(); str.Kind == parser.TokString {
						if off := findSQLSelectStar(str.Value); off >= 0 {
							out = append(out, fc.IssueAt(r.Offset+str.Offset+off, "Avoid using SELECT * in queries.", "*"))
						}
					}
				}
			}
		}
	}

	return out
}

// globalScopes matches CFLint's GlobalVarChecker global scopes (excluding
// component-owned `this`, which CFLint does not flag in CFCs).
var globalScopes = map[string]bool{
	"application": true,
	"session":     true,
	"server":      true,
	"request":     true,
	"form":        true,
	"url":         true,
	"cookie":      true,
	"cgi":         true,
	"client":      true,
	"cfthread":    true,
}

// checkGlobalVar matches CFLint's GlobalVarChecker (without CFLint's
// cross-file StackHandler state leak): flags each global scope referenced
// inside a component's top-level body or inside each function at most once per
// scope per function.
func checkGlobalVar(fc *FileContext) []report.Issue {
	src := fc.Text()
	spans := fc.ParseResult().FunctionSpans()
	bodies := fc.functionBodies()
	isComponent := strings.EqualFold(filepath.Ext(fc.Path), ".cfc")

	var (
		out         []report.Issue
		topReported = map[string]bool{}
	)

	// Scan component top-level script outside any function body. A template's
	// own code is where url and form belong, so there only functions count.
	for _, r := range fc.Regions() {
		if r.Kind != parser.RegionScript || !isComponent {
			continue
		}

		sc := parser.NewSourceScanner(r.Text)

		var prev parser.Token

		cur := sc.NextSkipComments()
		for cur.Kind != parser.TokEOF {
			next := sc.NextSkipComments()

			if cur.Kind == parser.TokString {
				absOff := r.Offset + cur.Offset
				if !bodies.inBody(absOff) {
					forEachStringHashExpr(cur, func(expr string, relOff int) {
						out = append(out, scanGlobalVarScript(fc, expr, absOff+relOff, topReported)...)
					})
				}
			}

			if cur.Kind == parser.TokIdent && (next.Kind == parser.TokDot || next.Kind == parser.TokLBracket) && prev.Kind != parser.TokDot {
				absOff := r.Offset + cur.Offset
				if !bodies.inBody(absOff) {
					low := strings.ToLower(cur.Value)
					if globalScopes[low] && !topReported[low] {
						topReported[low] = true

						out = append(out, fc.IssueAt(absOff, fmt.Sprintf("Identifier %s is global. Referencing in a CFC or function should be avoided.", cur.Value), cur.Value))
					}
				}
			}

			prev = cur
			cur = next
		}
	}

	// Scan each function body with its own per-function dedup map (inheriting
	// any scope already reported at component top-level, matching StackHandler's
	// per-file component -> function stack).
	for i := range spans {
		sp := &spans[i]

		body := sp.BodyText(src)
		if body == "" {
			continue
		}

		fnReported := maps.Clone(topReported)

		if sp.Params >= 0 {
			out = append(out, scanGlobalVarScript(fc, body, sp.Body, fnReported)...)
		} else {
			// In source order, so the first reference is the one reported,
			// as CFLint reports it: an @CFLintIgnore above that first line
			// then silences the function's finding.
			for _, pc := range globalVarTagPieces(body) {
				out = append(out, scanGlobalVarScript(fc, pc.text, sp.Body+pc.at, fnReported)...)
			}
		}
	}

	return out
}

// spanIndex answers whether an offset lies in a function's body, for files
// whose functions nest (a named function declared in another's body). Spans
// are sorted by Start; parent[i] is the innermost span enclosing span i, or
// -1. A lookup binary-searches the last span starting at or before the offset
// and walks up its ancestors: walking back through the list instead, and
// stopping at the first span that had ended, took code after a nested
// function for code outside every function.
type spanIndex struct {
	spans  []parser.FunctionSpan
	parent []int
}

func newSpanIndex(spans []parser.FunctionSpan) *spanIndex {
	parent := make([]int, len(spans))

	var stack []int

	for i := range spans {
		for len(stack) > 0 && spans[stack[len(stack)-1]].End <= spans[i].Start {
			stack = stack[:len(stack)-1]
		}

		parent[i] = -1
		if len(stack) > 0 {
			parent[i] = stack[len(stack)-1]
		}

		stack = append(stack, i)
	}

	return &spanIndex{spans: spans, parent: parent}
}

// inBody reports whether off lies in the body of any function.
func (x *spanIndex) inBody(off int) bool {
	spans := x.spans

	lo, hi := 0, len(spans)
	for lo < hi {
		mid := lo + (hi-lo)/2
		if spans[mid].Start <= off {
			lo = mid + 1
		} else {
			hi = mid
		}
	}

	for i := lo - 1; i >= 0; i = x.parent[i] {
		if spans[i].Body >= 0 && off >= spans[i].Body && off < spans[i].BodyEnd {
			return true
		}
	}

	return false
}

// nameAt is the name of the innermost function whose declaration holds off,
// parameters included, or "" when none does: what CFLint reports as the
// function an argument's finding is in.
func (x *spanIndex) nameAt(off int) string {
	spans := x.spans

	lo, hi := 0, len(spans)
	for lo < hi {
		mid := lo + (hi-lo)/2
		if spans[mid].Start <= off {
			lo = mid + 1
		} else {
			hi = mid
		}
	}

	for i := lo - 1; i >= 0; i = x.parent[i] {
		if off >= spans[i].Start && off < spans[i].End {
			return spans[i].Name
		}
	}

	return ""
}

// globalVarTagPieces returns, in source order, the expressions a tag
// function's body evaluates: its <cfscript> blocks, the insides of <cfset>,
// <cfif>, <cfelseif> and <cfreturn>, each `#expr#` in another CF tag's
// attributes but <cfargument>'s (`<cfqueryparam value="#REQUEST.user.id#">`),
// and each `#expr#` in a <cfoutput> block's text. Only the first two were read, so a function
// whose first global reference sat in an attribute was reported at a later
// line, below the @CFLintIgnore meant for it, or not at all.
func globalVarTagPieces(body string) []codePiece {
	var pieces []codePiece

	exprTags := map[string]bool{"cfset": true, "cfif": true, "cfelseif": true, "cfreturn": true}

	for _, r := range regionsAt(body, 0) {
		if r.Kind == parser.RegionScript {
			pieces = append(pieces, codePiece{r.Text, r.Offset})

			continue
		}

		outputDepth, outputFrom := 0, 0

		for _, tag := range parser.CFTags(r.Text) {
			txt := tag.Text()

			switch {
			case tag.Name == "cfoutput" && !tag.Close:
				if outputDepth == 0 {
					outputFrom = tag.End
				}

				outputDepth++
			case tag.Name == "cfoutput" && outputDepth > 0:
				outputDepth--
				if outputDepth == 0 {
					pieces = appendHashExprs(pieces, r.Text[outputFrom:tag.Start], r.Offset+outputFrom)
				}
			case tag.Close || tag.Name == "cfscript" || tag.Name == "cfargument":
				// CFLint reads no <cfargument> attribute for this rule, so a
				// `default="#REQUEST.user.id#"` is not reported by either.
			case exprTags[tag.Name]:
				if len(txt) > len(tag.Name)+2 {
					innerStart := len(tag.Name) + 1
					pieces = append(pieces, codePiece{txt[innerStart : len(txt)-1], r.Offset + tag.Start + innerStart})
				}
			default:
				pieces = appendHashExprs(pieces, txt, r.Offset+tag.Start)
			}
		}
	}

	slices.SortStableFunc(pieces, func(a, b codePiece) int { return cmp.Compare(a.at, b.at) })

	return pieces
}

// appendHashExprs appends each unescaped `#expr#` in text, at its offset
// (text starting at base).
func appendHashExprs(pieces []codePiece, text string, base int) []codePiece {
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
			break
		}

		if expr := text[i+1 : end]; strings.TrimSpace(expr) != "" {
			pieces = append(pieces, codePiece{expr, base + i + 1})
		}

		i = end + 1
	}

	return pieces
}

func scanGlobalVarScript(fc *FileContext, text string, baseOffset int, reported map[string]bool) []report.Issue {
	sc := parser.NewSourceScanner(text)

	var (
		prev parser.Token
		out  []report.Issue
	)

	cur := sc.NextSkipComments()
	for cur.Kind != parser.TokEOF {
		next := sc.NextSkipComments()

		if cur.Kind == parser.TokString {
			forEachStringHashExpr(cur, func(expr string, relOff int) {
				out = append(out, scanGlobalVarScript(fc, expr, baseOffset+cur.Offset+relOff, reported)...)
			})
		}

		if cur.Kind == parser.TokIdent && (next.Kind == parser.TokDot || next.Kind == parser.TokLBracket) && prev.Kind != parser.TokDot {
			low := strings.ToLower(cur.Value)
			if globalScopes[low] && !reported[low] {
				reported[low] = true

				out = append(out, fc.IssueAt(baseOffset+cur.Offset, fmt.Sprintf("Identifier %s is global. Referencing in a CFC or function should be avoided.", cur.Value), cur.Value))
			}
		}

		prev = cur
		cur = next
	}

	return out
}
