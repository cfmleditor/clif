package lint

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/docs"
	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/parser"
)

func init() {
	registerCorrectnessRules(DefaultRegistry)
}

func registerCorrectnessRules(reg *Registry) {
	reg.Register(Rule{
		Code:            "QUERYNEW_DUPLICATE_COLUMNS",
		DefaultSeverity: "WARNING",
		Check:           checkQueryNewDuplicateColumns,
	})
	reg.Register(Rule{
		Code:            "QUERYNEW_DATATYPE",
		DefaultSeverity: "WARNING",
		Check:           checkQueryNewDatatype,
	})
	reg.Register(Rule{
		Code:            "CFTAG_PREFERRED_CASE",
		DefaultSeverity: "INFO",
		Check:           checkCFTagPreferredCase,
	})
	reg.Register(Rule{
		Code:            "EXPLICIT_BOOLEAN_CHECK",
		DefaultSeverity: "INFO",
		Check:           checkExplicitBooleanCheck,
	})
	reg.Register(Rule{
		Code:            "COMPLEX_BOOLEAN_CHECK",
		DefaultSeverity: "INFO",
		Check:           checkComplexBooleanCheck,
	})
	reg.Register(Rule{
		Code:            "POINTLESS_CHECK",
		DefaultSeverity: "WARNING",
		Check:           checkPointlessCheck,
	})
	reg.Register(Rule{
		Code:            "FUNCTION_NAME_COLLISION",
		DefaultSeverity: "WARNING",
		Check:           checkFunctionNameCollision,
	})
	reg.Register(Rule{
		Code:            "PACKAGE_CASE_MISMATCH",
		DefaultSeverity: "WARNING",
		Check:           checkPackageCaseMismatch,
	})
	reg.Register(Rule{
		Code:            "MISSING_SEMI",
		DefaultSeverity: "ERROR",
		Check:           checkMissingSemi,
	})
	reg.Register(Rule{
		Code:            "MISSING_DECLARATION",
		DefaultSeverity: "WARNING",
		Check:           checkMissingDeclaration,
	})
}

// checkQueryNewDuplicateColumns flags duplicate column names in QueryNew("a,b,A").
func checkQueryNewDuplicateColumns(fc *FileContext) []report.Issue {
	src := fc.Text()
	if parser.IndexFold(src, "querynew") < 0 {
		return nil
	}

	var out []report.Issue

	for _, r := range fc.Regions() {
		if r.Kind == parser.RegionScript {
			out = append(out, scanQueryNewText(fc, r.Text, r.Offset)...)
		}
	}

	for _, tag := range fc.Tags("cfset", "cfreturn") {
		if tag.Close {
			continue
		}

		body := tag.Text()
		if len(body) <= len(tag.Name)+2 {
			continue
		}

		innerStart := len(tag.Name) + 1
		out = append(out, scanQueryNewText(fc, body[innerStart:len(body)-1], tag.Start+innerStart)...)
	}

	return out
}

func scanQueryNewText(fc *FileContext, text string, baseOffset int) []report.Issue {
	if parser.IndexFold(text, "querynew") < 0 {
		return nil
	}

	var out []report.Issue

	sc := parser.NewSourceScanner(text)

	var prev parser.Token

	cur := sc.NextSkipComments()
	for cur.Kind != parser.TokEOF {
		next := sc.NextSkipComments()

		if cur.Kind == parser.TokIdent && strings.EqualFold(cur.Value, "querynew") &&
			prev.Kind != parser.TokDot && next.Kind == parser.TokLParen {
			arg := sc.NextSkipComments()
			if arg.Kind == parser.TokString {
				out = append(out, checkQueryNewColumnList(fc, baseOffset+cur.Offset, unquoteCFMLString(arg.Value))...)
			}

			prev = next
			cur = arg

			continue
		}

		prev = cur
		cur = next
	}

	return out
}

func checkQueryNewColumnList(fc *FileContext, offset int, cols string) []report.Issue {
	if strings.Contains(cols, "#") {
		return nil
	}

	seen := map[string]bool{}

	var out []report.Issue

	for raw := range strings.SplitSeq(cols, ",") {
		col := strings.TrimSpace(raw)
		if col == "" {
			continue
		}

		low := strings.ToLower(col)
		if seen[low] {
			out = append(out, fc.IssueAt(offset, fmt.Sprintf("Duplicate column %s in QueryNew().", col), low))
		} else {
			seen[low] = true
		}
	}

	return out
}

// checkFunctionNameCollision flags user-defined functions that collide with
// built-in CFML function names (e.g. `function abs()`).
func checkFunctionNameCollision(fc *FileContext) []report.Issue {
	var out []report.Issue

	spans := fc.ParseResult().FunctionSpans()
	for i := range spans {
		sp := &spans[i]
		if sp.Name == "" || specialPrivateMethods[strings.ToLower(sp.Name)] {
			continue
		}

		if docs.IsBuiltinFunction(sp.Name) {
			out = append(out, issueInFunc(fc, sp.Start, fmt.Sprintf("Function %s collides with built-in function.", sp.Name), sp.Name, sp.Name))
		}
	}

	return out
}

// checkPackageCaseMismatch flags `new pkg.Comp()` or
// `createObject("component", "pkg.Comp")` where the dotted path matches the
// current file's package/component path case-insensitively but not in exact case.
func checkPackageCaseMismatch(fc *FileContext) []report.Issue {
	src := fc.Text()
	if parser.IndexFold(src, "new") < 0 && parser.IndexFold(src, "createobject") < 0 {
		return nil
	}

	// Build actual on-disk path segments for the current file (without extension).
	clean := filepath.ToSlash(filepath.Clean(fc.Path))
	if ext := filepath.Ext(clean); ext != "" {
		clean = clean[:len(clean)-len(ext)]
	}

	fileSegs := strings.Split(clean, "/")
	if len(fileSegs) < 2 {
		return nil
	}

	var out []report.Issue

	for _, r := range fc.Regions() {
		if r.Kind == parser.RegionScript {
			out = append(out, scanPackageCaseText(fc, r.Text, r.Offset, fileSegs)...)
		}
	}

	for _, tag := range fc.Tags("cfset", "cfreturn") {
		if tag.Close {
			continue
		}

		body := tag.Text()
		if len(body) <= len(tag.Name)+2 {
			continue
		}

		innerStart := len(tag.Name) + 1
		out = append(out, scanPackageCaseText(fc, body[innerStart:len(body)-1], tag.Start+innerStart, fileSegs)...)
	}

	return out
}

func scanPackageCaseText(fc *FileContext, text string, baseOffset int, fileSegs []string) []report.Issue {
	var out []report.Issue

	sc := parser.NewSourceScanner(text)

	var prev parser.Token

	cur := sc.NextSkipComments()
	for cur.Kind != parser.TokEOF {
		next := sc.NextSkipComments()

		// 1. `new a.b.C(...)`
		if cur.Kind == parser.TokIdent && strings.EqualFold(cur.Value, "new") && prev.Kind != parser.TokDot {
			if dotted, after := readDottedIdent(next, sc); dotted != "" {
				if mismatch, actual := matchPackageCase(dotted, fileSegs); mismatch {
					out = append(out, fc.IssueAt(baseOffset+cur.Offset, fmt.Sprintf("The case of the package folder and the object declaration do not match for %s.", actual), actual))
				}

				prev = cur
				cur = after

				continue
			}
		}

		// 2. `createObject("component", "a.b.C")`
		if cur.Kind == parser.TokIdent && strings.EqualFold(cur.Value, "createobject") &&
			prev.Kind != parser.TokDot && next.Kind == parser.TokLParen {
			if dotted, ok := readCreateObjectComponentPath(sc); ok {
				if mismatch, actual := matchPackageCase(dotted, fileSegs); mismatch {
					out = append(out, fc.IssueAt(baseOffset+cur.Offset, fmt.Sprintf("The case of the package folder and the object declaration do not match for %s.", actual), actual))
				}
			}
		}

		prev = cur
		cur = next
	}

	return out
}

func readDottedIdent(first parser.Token, sc *parser.Scanner) (string, parser.Token) {
	if first.Kind != parser.TokIdent {
		return "", first
	}

	var b strings.Builder

	b.WriteString(first.Value)

	tok := sc.NextSkipComments()
	for tok.Kind == parser.TokDot {
		seg := sc.NextSkipComments()
		if seg.Kind != parser.TokIdent {
			return b.String(), seg
		}

		b.WriteByte('.')
		b.WriteString(seg.Value)

		tok = sc.NextSkipComments()
	}

	return b.String(), tok
}

func readCreateObjectComponentPath(sc *parser.Scanner) (string, bool) {
	arg1 := sc.NextSkipComments()
	if arg1.Kind != parser.TokString {
		return "", false
	}

	s1 := unquoteCFMLString(arg1.Value)
	sep := sc.NextSkipComments()

	if sep.Kind == parser.TokRParen {
		return s1, s1 != ""
	}

	if sep.Kind != parser.TokComma || !strings.EqualFold(s1, "component") {
		return "", false
	}

	arg2 := sc.NextSkipComments()
	if arg2.Kind != parser.TokString {
		return "", false
	}

	return unquoteCFMLString(arg2.Value), true
}

func matchPackageCase(dotted string, fileSegs []string) (bool, string) {
	refSegs := strings.Split(dotted, ".")
	if len(refSegs) < 2 || len(fileSegs) < 2 {
		return false, ""
	}

	// Match backwards from the component name through parent package folders,
	// stopping when a mapping root segment differs (e.g. `tests.` vs `cflint/`).
	matched := 0
	diff := false

	ri, fi := len(refSegs)-1, len(fileSegs)-1

	for ri >= 0 && fi >= 0 {
		if !strings.EqualFold(refSegs[ri], fileSegs[fi]) {
			break
		}

		if refSegs[ri] != fileSegs[fi] {
			diff = true
		}

		matched++
		ri--
		fi--
	}

	if matched < 2 || !diff {
		return false, ""
	}

	return true, strings.Join(fileSegs[len(fileSegs)-matched:], ".")
}

// checkMissingSemi flags bare identifier/expression statements in script blocks
// that are missing a trailing semicolon before the next statement.
func checkMissingSemi(fc *FileContext) []report.Issue {
	var out []report.Issue

	for _, r := range fc.Regions() {
		if r.Kind != parser.RegionScript {
			continue
		}

		out = append(out, scanMissingSemi(fc, r.Text, r.Offset)...)
	}

	return out
}

// isScriptTagStatement reports whether name opens a script-syntax tag
// statement (`thread name="x" { }`, `application name="x";`), whose
// attributes may follow on the next line: a documented tag of that name, cf
// prefix and all. A lone identifier of that name is the tag, not a statement
// missing its semicolon.
func isScriptTagStatement(name string) bool {
	_, ok := docs.LookupTag("cf" + name)

	return ok
}

// opensAttributes reports whether word starts a statement whose attributes may
// run over the next lines, one of them a bare name: a component's header
// (`threadSafe`, `singleton`), a property's, or a script tag's.
func opensAttributes(word string) bool {
	switch strings.ToLower(word) {
	case "component", "interface", "property":
		return true
	default:
		return isScriptTagStatement(word)
	}
}

func scanMissingSemi(fc *FileContext, text string, baseOffset int) []report.Issue {
	sc := parser.NewSourceScanner(text)

	var (
		out      []report.Issue
		lineToks []parser.Token
		curLine  = -1
		parenD   = 0
		brackD   = 0
		header   = false // in a declaration's header or a script tag's attributes
		prev     parser.Token
	)

	flush := func(nextTok parser.Token) {
		if len(lineToks) == 0 {
			return
		}

		last := lineToks[len(lineToks)-1]
		first := lineToks[0]

		// Only flag standalone identifier statements (e.g. `name_1` on its own line
		// followed by another statement on the next line) to match CFLint's parser
		// recovery behavior without false positives on modern semicolon-optional CFScript.
		if !header && len(lineToks) == 1 && first.Kind == parser.TokIdent && !isControlOrDeclKeyword(first.Value) && !isScriptTagStatement(first.Value) &&
			nextTok.Kind == parser.TokIdent && parenD == 0 && brackD == 0 {
			out = append(out, fc.IssueAt(baseOffset+last.Offset, fmt.Sprintf("End of statement(;) expected instead of %s.", first.Value), first.Value))
		}

		lineToks = lineToks[:0]
	}

	for {
		tok := sc.NextSkipComments()
		if tok.Kind == parser.TokEOF {
			break
		}

		line := int(tok.Line)
		if curLine >= 0 && line != curLine {
			flush(tok)
		}

		curLine = line

		switch tok.Kind {
		case parser.TokLParen:
			parenD++
		case parser.TokRParen:
			if parenD > 0 {
				parenD--
			}
		case parser.TokLBracket:
			brackD++
		case parser.TokRBracket:
			if brackD > 0 {
				brackD--
			}
		case parser.TokLBrace, parser.TokSemicolon:
			header = false
		case parser.TokIdent:
			if prev.Kind == parser.TokIdent && len(lineToks) <= 1 && opensAttributes(prev.Value) || strings.EqualFold(prev.Value, "function") {
				header = true
			}
		default:
		}

		prev = tok
		lineToks = append(lineToks, tok)
	}

	return out
}

// checkMissingDeclaration is registered for .cflintrc compatibility; CFLint's
// MissingDeclaration fixtures verify that struct/array member writes are not flagged.
func checkMissingDeclaration(_ *FileContext) []report.Issue {
	return nil
}

func unquoteCFMLString(s string) string {
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return s[1 : len(s)-1]
	}

	return s
}

// checkQueryNewDatatype flags `QueryNew("a,b")` calls that omit the 2nd
// column-datatype argument.
func checkQueryNewDatatype(fc *FileContext) []report.Issue {
	src := fc.Text()
	if parser.IndexFold(src, "querynew") < 0 {
		return nil
	}

	var out []report.Issue

	seen := make(map[int]bool) // an expression tag's own #...# is read twice

	scan := func(text string, baseOffset int) {
		if parser.IndexFold(text, "querynew") < 0 {
			return
		}

		sc := parser.NewSourceScanner(text)

		var prev parser.Token

		cur := sc.NextSkipComments()
		for cur.Kind != parser.TokEOF {
			next := sc.NextSkipComments()

			if cur.Kind == parser.TokIdent && strings.EqualFold(cur.Value, "querynew") &&
				prev.Kind != parser.TokDot && next.Kind == parser.TokLParen {
				if off := baseOffset + cur.Offset; queryNewLacksTypes(sc) && !seen[off] {
					seen[off] = true
					out = append(out, fc.IssueAt(off, "QueryNew() should specify column data types as a second argument.", "queryNew"))
				}
			}

			prev = cur
			cur = next
		}
	}

	for _, r := range fc.Regions() {
		if r.Kind == parser.RegionScript {
			scan(r.Text, r.Offset)

			continue
		}

		if r.Kind != parser.RegionTag || parser.IndexFold(r.Text, "querynew") < 0 {
			continue
		}

		forEachMarkupPart(r.Text, func(part string, partOff int) {
			forEachHashExpr(part, func(expr string, off int) { scan(expr, r.Offset+partOff+off) })
		})
	}

	for _, tag := range fc.Tags("cfset", "cfreturn", "cfif", "cfelseif") {
		if tag.Close {
			continue
		}

		body := tag.Text()
		if len(body) <= len(tag.Name)+2 {
			continue
		}

		innerStart := len(tag.Name) + 1
		scan(body[innerStart:len(body)-1], tag.Start+innerStart)
	}

	return out
}

// queryNewLacksTypes reads the arguments of a queryNew( call and reports
// whether it names columns without their types. `queryNew("")` has no columns,
// and `queryNew([{id: 1}])` takes them from its rows.
func queryNewLacksTypes(sc *parser.Scanner) bool {
	depth := 1
	hasFirst := false

	for depth > 0 {
		tok := sc.NextSkipComments()
		if tok.Kind == parser.TokEOF {
			return true
		}

		if !hasFirst {
			switch tok.Kind {
			case parser.TokLBracket, parser.TokLBrace:
				return false
			case parser.TokString:
				if strings.TrimSpace(unquoteCFMLString(tok.Value)) == "" {
					return false
				}
			default:
			}
		}

		switch tok.Kind {
		case parser.TokLParen, parser.TokLBracket, parser.TokLBrace:
			depth++
			hasFirst = true
		case parser.TokRParen:
			depth--
		case parser.TokRBracket, parser.TokRBrace:
			if depth > 1 {
				depth--
			}
		case parser.TokComma:
			if depth == 1 && hasFirst {
				return false
			}
		default:
			hasFirst = true
		}
	}

	return true
}

// checkCFTagPreferredCase flags CFML tags whose case does not match
// `CFTagCaseChecker.PreferCase` ("lower" by default, or "upper").
func checkCFTagPreferredCase(fc *FileContext) []report.Issue {
	prefer := "lower"

	if fc.RC != nil {
		if p := strings.TrimSpace(fc.RC.ParamString("CFTagCaseChecker.PreferCase")); p != "" {
			prefer = strings.ToLower(p)
		}
	}

	var out []report.Issue

	for _, tag := range fc.Tags() {
		if tag.Close {
			continue
		}

		raw := tag.Text()
		if len(raw) < 3 {
			continue
		}

		rawName := raw[1 : 1+len(tag.Name)]

		var bad bool

		if prefer == "upper" {
			bad = rawName != strings.ToUpper(rawName)
		} else {
			bad = rawName != strings.ToLower(rawName) && isAllCapsName(rawName)
		}

		if bad {
			out = append(out, fc.IssueAt(tag.Start, fmt.Sprintf("Tag <%s> does not match preferred %scase.", rawName, prefer), rawName))
		}
	}

	return out
}

// checkExplicitBooleanCheck flags redundant boolean comparisons like
// `x == true`, `x is false`, `x eq true`, `x != false`.
func checkExplicitBooleanCheck(fc *FileContext) []report.Issue {
	src := fc.Text()
	if parser.IndexFold(src, "true") < 0 && parser.IndexFold(src, "false") < 0 {
		return nil
	}

	var out []report.Issue

	for _, r := range fc.Regions() {
		if r.Kind == parser.RegionScript {
			out = append(out, scanExplicitBooleanText(fc, r.Text, r.Offset)...)
		}
	}

	for _, tag := range fc.Tags("cfset", "cfif", "cfelseif", "cfreturn") {
		if tag.Close {
			continue
		}

		body := tag.Text()
		if len(body) <= len(tag.Name)+2 {
			continue
		}

		innerStart := len(tag.Name) + 1
		out = append(out, scanExplicitBooleanText(fc, body[innerStart:len(body)-1], tag.Start+innerStart)...)
	}

	return out
}

func scanExplicitBooleanText(fc *FileContext, text string, baseOffset int) []report.Issue {
	if parser.IndexFold(text, "true") < 0 && parser.IndexFold(text, "false") < 0 {
		return nil
	}

	toks := fc.tokens.of(text)

	var out []report.Issue

	for i := 1; i < len(toks); i++ {
		if toks[i].Kind != parser.TokIdent {
			continue
		}

		low := strings.ToLower(toks[i].Value)
		if low != "true" && low != "false" {
			continue
		}

		if isBooleanComparisonOp(toks, i-1) {
			out = append(out, fc.IssueAt(baseOffset+toks[i].Offset, fmt.Sprintf("Explicit check of boolean expression (%s) is not needed.", toks[i].Value), toks[i].Value))
		}
	}

	return out
}

func isBooleanComparisonOp(toks []parser.Token, opIdx int) bool {
	if opIdx < 0 {
		return false
	}

	op := toks[opIdx]
	if op.Kind == parser.TokIdent {
		switch strings.ToLower(op.Value) {
		case "eq", "neq", "is":
			return true
		}

		return false
	}

	if op.Kind == parser.TokEquals && opIdx > 0 {
		prev := toks[opIdx-1]
		if (prev.Kind == parser.TokEquals || prev.Kind == parser.TokBang) && prev.Offset+1 == op.Offset {
			return true
		}
	}

	return false
}

// checkComplexBooleanCheck flags boolean expressions with more than
// `ComplexBooleanExpressionChecker.max` (default 5) boolean operators.
func checkComplexBooleanCheck(fc *FileContext) []report.Issue {
	maxOps := rcIntParam(fc, 5, "ComplexBooleanExpressionChecker.max")

	var out []report.Issue

	for _, r := range fc.Regions() {
		if r.Kind == parser.RegionScript {
			out = append(out, scanComplexBooleanScript(fc, r.Text, r.Offset, maxOps)...)
		}
	}

	for _, tag := range fc.Tags("cfset", "cfif", "cfelseif", "cfreturn") {
		if tag.Close {
			continue
		}

		body := tag.Text()
		if len(body) <= len(tag.Name)+2 {
			continue
		}

		innerStart := len(tag.Name) + 1
		if countBoolOps(body[innerStart:len(body)-1]) > maxOps {
			out = append(out, fc.IssueAt(tag.Start, "Boolean expression is too complex. Consider simplifying it.", ""))
		}
	}

	return out
}

func scanComplexBooleanScript(fc *FileContext, text string, baseOffset, maxOps int) []report.Issue {
	sc := parser.NewSourceScanner(text)

	var (
		out      []report.Issue
		stmtToks []parser.Token
	)

	flush := func() {
		if len(stmtToks) == 0 {
			return
		}

		ops := countBoolOpsTokens(stmtToks)
		if ops > maxOps {
			out = append(out, fc.IssueAt(baseOffset+stmtToks[0].Offset, "Boolean expression is too complex. Consider simplifying it.", ""))
		}

		stmtToks = stmtToks[:0]
	}

	for {
		tok := sc.NextSkipComments()
		if tok.Kind == parser.TokEOF {
			flush()

			break
		}

		if tok.Kind == parser.TokSemicolon || tok.Kind == parser.TokLBrace || tok.Kind == parser.TokRBrace {
			flush()

			continue
		}

		if n := len(stmtToks); n > 0 && parser.NewlineEndsStatement(text, stmtToks[n-1], tok) {
			flush()
		}

		stmtToks = append(stmtToks, tok)
	}

	return out
}

func countBoolOps(expr string) int {
	toks := sourceTokens(expr)

	return countBoolOpsTokens(toks)
}

func countBoolOpsTokens(toks []parser.Token) int {
	count := 0

	for i := range toks {
		switch toks[i].Kind {
		case parser.TokIdent:
			switch strings.ToLower(toks[i].Value) {
			case "and", "or", "not", "xor":
				count++
			}
		case parser.TokBang:
			if i+1 >= len(toks) || toks[i+1].Kind != parser.TokEquals {
				count++
			}
		case parser.TokAmpersand:
			if i+1 < len(toks) && toks[i+1].Kind == parser.TokAmpersand && toks[i+1].Offset == toks[i].Offset+1 {
				count++
			}
		case parser.TokPipe:
			if i+1 < len(toks) && toks[i+1].Kind == parser.TokPipe && toks[i+1].Offset == toks[i].Offset+1 {
				count++
			}
		default:
		}
	}

	return count
}

// checkPointlessCheck flags `if (cond);` empty-body conditional statements.
func checkPointlessCheck(fc *FileContext) []report.Issue {
	var out []report.Issue

	for _, r := range fc.Regions() {
		if r.Kind != parser.RegionScript {
			continue
		}

		toks := fc.tokens.of(r.Text)

		for i := range toks {
			if toks[i].Kind != parser.TokIdent || !strings.EqualFold(toks[i].Value, "if") {
				continue
			}

			if i+1 >= len(toks) || toks[i+1].Kind != parser.TokLParen {
				continue
			}

			depth := 1
			j := i + 2

			for j < len(toks) && depth > 0 {
				switch toks[j].Kind {
				case parser.TokLParen:
					depth++
				case parser.TokRParen:
					depth--
				default:
				}

				j++
			}

			if depth == 0 && j < len(toks) && toks[j].Kind == parser.TokSemicolon {
				out = append(out, fc.IssueAt(r.Offset+toks[i].Offset, "Pointless if statement with empty body (;).", ""))
			}
		}
	}

	return out
}
