package lint

import (
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/parser"
)

const (
	sqlSemicolonMessage = "Avoid using semicolons in CFML queries."
	sqlCommentMessage   = "Avoid using SQL comments in CFML queries; use CFML comments (<!--- --->) instead."
)

func init() {
	registerQuerySyntaxRules(DefaultRegistry)
}

func registerQuerySyntaxRules(reg *Registry) {
	reg.Register(Rule{
		Code:            "SQL_SEMICOLON",
		DefaultSeverity: "WARNING",
		Check:           checkSQLSemicolon,
	})
	reg.Register(Rule{
		Code:            "SQL_COMMENT",
		DefaultSeverity: "WARNING",
		Check:           checkSQLComment,
	})
}

type querySyntaxAnalysis struct {
	semicolons         []int
	comments           []sqlCommentMatch
	disallowedKeywords []sqlKeywordMatch
	mutationsNoWhere   []sqlKeywordMatch
	nolockHints        []int
}

type sqlCommentMatch struct {
	offset int
	kind   string // "--" or "/*"
}

func checkSQLSemicolon(fc *FileContext) []report.Issue {
	a := fc.querySyntaxAnalysis()
	if len(a.semicolons) == 0 {
		return nil
	}

	out := make([]report.Issue, 0, len(a.semicolons))
	for _, off := range a.semicolons {
		out = append(out, fc.IssueAt(off, sqlSemicolonMessage, ";"))
	}

	return out
}

func checkSQLComment(fc *FileContext) []report.Issue {
	a := fc.querySyntaxAnalysis()
	if len(a.comments) == 0 {
		return nil
	}

	out := make([]report.Issue, 0, len(a.comments))
	for _, cm := range a.comments {
		out = append(out, fc.IssueAt(cm.offset, sqlCommentMessage, cm.kind))
	}

	return out
}

// analyzeQuerySyntax scans every <cfquery> body and every queryExecute()/setSQL()
// SQL string argument in the file once, recording undesired SQL syntax outside
// SQL string literals, quoted identifiers, CFML comments, CFML tags, and
// `#expr#` interpolations.
func analyzeQuerySyntax(fc *FileContext) *querySyntaxAnalysis {
	a := &querySyntaxAnalysis{}
	src := fc.Text()

	hasTag := parser.IndexFold(src, "<cfquery") >= 0
	hasScript := parser.IndexFold(src, "queryExecute") >= 0 || parser.IndexFold(src, "setSQL") >= 0

	if !hasTag && !hasScript {
		return a
	}

	if hasTag {
		scanCFQueryTagBodies(fc, src, a)
	}

	if hasScript {
		scanScriptQueryBodies(fc, a)
	}

	return a
}

func scanCFQueryTagBodies(fc *FileContext, src string, out *querySyntaxAnalysis) {
	openEnd := -1
	isQoQ := false

	for _, tag := range fc.Tags("cfquery") {
		if !tag.Close {
			openEnd = tag.End
			dbtype, ok := tag.Attr("dbtype")
			isQoQ = ok && strings.EqualFold(strings.TrimSpace(dbtype), "query")

			continue
		}

		if openEnd >= 0 && tag.Start > openEnd {
			body := src[openEnd:tag.Start]
			scanSQLBody(body, openEnd, nil, true, isQoQ, out)
		}

		openEnd = -1
		isQoQ = false
	}
}

func scanScriptQueryBodies(fc *FileContext, out *querySyntaxAnalysis) {
	// Reuse the source-ordered tag slice. Filtering several names through
	// Tags would allocate another slice containing almost every cfset.
	for _, tag := range fc.Tags() {
		if tag.Close {
			continue
		}

		switch tag.Name {
		case "cfset", "cfif", "cfelseif", "cfreturn":
			start := 1 + len(tag.Name)
			scanScriptRegionQueries(parser.Region{Text: tag.Text()[start:], Offset: tag.Start + start}, out)
		}
	}

	for _, r := range fc.Regions() {
		if r.Kind != parser.RegionScript {
			continue
		}

		scanScriptRegionQueries(r, out)
	}
}

func scanScriptRegionQueries(r parser.Region, out *querySyntaxAnalysis) {
	if parser.IndexFold(r.Text, "queryExecute") < 0 && parser.IndexFold(r.Text, "setSQL") < 0 {
		return
	}

	sc := parser.NewSourceScanner(r.Text)
	prev := parser.Token{Kind: parser.TokEOF}

	for {
		cur := nextCode(sc)
		if cur.Kind == parser.TokEOF {
			return
		}

		if cur.Kind == parser.TokIdent && isScriptQueryFunc(cur.Value, prev.Kind) && peekCode(sc).Kind == parser.TokLParen {
			_ = nextCode(sc) // consume '('

			scanSQLArgument(sc, r.Offset, out)
		}

		prev = cur
	}
}

// A single unescaped positional literal already has a contiguous source
// range. Only the general reader needs to map decoded bytes back to CFML.
func scanSQLArgument(sc *parser.Scanner, base int, out *querySyntaxAnalysis) {
	state := sc.Save()
	tok := nextCode(sc)

	if tok.Kind == parser.TokString && len(tok.Value) >= 2 {
		lit := tok.Value
		body := lit[1 : len(lit)-1]

		if lit[0] == lit[len(lit)-1] && strings.IndexByte(body, lit[0]) < 0 {
			switch nextCode(sc).Kind {
			case parser.TokRParen, parser.TokComma:
				scanSQLBody(body, base+tok.Offset+1, nil, false, false, out)

				return
			default:
			}
		}
	}

	sc.Restore(state)

	buf, offsets := readScriptSQLArg(sc, base)
	if len(buf) > 0 {
		scanSQLBody(string(buf), 0, offsets, false, false, out)
	}
}

func isScriptQueryFunc(name string, prevKind parser.TokenKind) bool {
	if strings.EqualFold(name, "setSQL") {
		return true
	}

	return prevKind != parser.TokDot && strings.EqualFold(name, "queryExecute")
}

// consumeNamedArgSep consumes a named-argument separator (`=` or `:`) if one
// immediately follows in sc, leaving `==` untouched so equality expressions in a
// positional argument are not misread as named arguments.
func consumeNamedArgSep(sc *parser.Scanner) bool {
	st := sc.Save()
	sep := nextCode(sc)

	switch sep.Kind {
	case parser.TokColon:
		return true
	case parser.TokEquals:
		after := peekCode(sc)
		if after.Kind == parser.TokEquals && after.Offset == sep.Offset+1 {
			sc.Restore(st)

			return false
		}

		return true
	default:
		sc.Restore(st)

		return false
	}
}

// readScriptSQLArg reads the SQL argument from a queryExecute(...) or setSQL(...)
// call right after its opening '('. It accepts either the positional first
// argument or a named `sql = ...` argument, concatenating `&`-joined string
// literals while preserving each decoded byte's source file offset.
func readScriptSQLArg(sc *parser.Scanner, regionOffset int) ([]byte, []int) {
	var (
		buf     []byte
		offsets []int
	)

	argIdx := 0
	atArgStart := true
	inSQLArg := false

	var (
		depth  nestingDepth
		groups int
	)

	canGroup := true

	for {
		tok := nextCode(sc)
		if tok.Kind == parser.TokEOF {
			return buf, offsets
		}

		atTop := depth.atTop()

		if atTop && tok.Kind == parser.TokRParen && groups > 0 {
			groups--
			canGroup = false

			continue
		}

		if atTop && tok.Kind == parser.TokRParen {
			return buf, offsets
		}

		if atTop && tok.Kind == parser.TokComma {
			if inSQLArg {
				return buf, offsets
			}

			argIdx++
			atArgStart = true

			continue
		}

		if atArgStart && atTop {
			atArgStart = false

			if tok.Kind == parser.TokIdent && consumeNamedArgSep(sc) {
				inSQLArg = strings.EqualFold(tok.Value, "sql")

				continue
			}

			inSQLArg = argIdx == 0
		}

		// Grouping around a literal or concatenation is transparent. A
		// parenthesis after an identifier starts a nested call instead.
		if inSQLArg && atTop {
			if canGroup && tok.Kind == parser.TokLParen {
				groups++

				continue
			}

			canGroup = tok.Kind == parser.TokAmpersand
			buf, offsets = appendSQLArgToken(buf, offsets, tok, regionOffset)
		}

		depth.update(tok.Kind)
	}
}

func appendSQLArgToken(buf []byte, offsets []int, tok parser.Token, regionOffset int) ([]byte, []int) {
	switch tok.Kind {
	case parser.TokString:
		return appendCFStringSQL(buf, offsets, tok.Value, regionOffset+tok.Offset)
	case parser.TokAmpersand:
		return buf, offsets
	default:
		if len(buf) > 0 && buf[len(buf)-1] != ' ' {
			buf = append(buf, ' ')
			offsets = append(offsets, -1)
		}

		return buf, offsets
	}
}

type nestingDepth struct {
	paren   int
	bracket int
	brace   int
}

func (d *nestingDepth) atTop() bool {
	return d.paren == 0 && d.bracket == 0 && d.brace == 0
}

func (d *nestingDepth) update(kind parser.TokenKind) {
	switch kind {
	case parser.TokLParen:
		d.paren++
	case parser.TokRParen:
		if d.paren > 0 {
			d.paren--
		}
	case parser.TokLBracket:
		d.bracket++
	case parser.TokRBracket:
		if d.bracket > 0 {
			d.bracket--
		}
	case parser.TokLBrace:
		d.brace++
	case parser.TokRBrace:
		if d.brace > 0 {
			d.brace--
		}
	default:
	}
}

// appendCFStringSQL decodes a CFScript string literal (unescaping doubled
// quotes) into buf while recording each byte's source offset in offsets.
func appendCFStringSQL(buf []byte, offsets []int, lit string, litOffset int) ([]byte, []int) {
	if len(lit) < 2 {
		return buf, offsets
	}

	quote := lit[0]
	end := len(lit) - 1

	for i := 1; i < end; i++ {
		c := lit[i]
		if c == quote && i+1 < end && lit[i+1] == quote {
			buf = append(buf, quote)
			offsets = append(offsets, litOffset+i)
			i++

			continue
		}

		buf = append(buf, c)
		offsets = append(offsets, litOffset+i)
	}

	return buf, offsets
}

// scanSQLBody scans a SQL query body for semicolons and SQL comments (`--` and
// `/* ... */`), skipping SQL quoted strings/identifiers, `#expr#`
// interpolations, and (when inTag is true) CFML comments and embedded `<cf...>`
// tags.
func scanSQLBody(body string, baseOffset int, offsets []int, inTag, isQoQ bool, out *querySyntaxAnalysis) {
	fileOff := func(i int) int {
		if offsets != nil {
			return offsets[i]
		}

		return baseOffset + i
	}

	tracker := newSQLStmtTracker(out, isQoQ)
	arrayDepth := 0

	for i := 0; i < len(body); {
		switch body[i] {
		case '<':
			i = advanceSQLMarkup(body, i, inTag)
		case '#':
			if i+1 < len(body) && body[i+1] == '#' {
				i += 2

				continue
			}

			if end := hashExprEnd(body, i+1); end >= 0 {
				tracker.onDynamic()

				i = end + 1

				continue
			}

			i++
		case '\'', '"', '`':
			i = skipSQLQuoted(body, i, body[i], inTag)
		case '[':
			// PostgreSQL ARRAY constructors contain expressions. Their
			// nested closing brackets are not escaped SQL Server quotes.
			if arrayDepth > 0 || startsSQLArray(body, i) {
				arrayDepth++
				i++

				continue
			}

			// SQL Server escapes a closing bracket by doubling it.
			i = skipSQLQuoted(body, i, ']', inTag)
		case ']':
			if arrayDepth > 0 {
				arrayDepth--
			}

			i++
		case '(':
			tracker.onLParen()

			i++
		case ')':
			tracker.onRParen()

			i++
		case '{':
			tracker.onLBrace(body, i)

			i++
		case '-':
			if i+1 < len(body) && body[i+1] == '-' {
				if off := fileOff(i); off >= 0 {
					out.comments = append(out.comments, sqlCommentMatch{offset: off, kind: "--"})
				}

				i = skipSQLLineComment(body, i+2)

				continue
			}

			i++
		case '/':
			if i+1 < len(body) && body[i+1] == '*' {
				if off := fileOff(i); off >= 0 {
					out.comments = append(out.comments, sqlCommentMatch{offset: off, kind: "/*"})
				}

				i = skipSQLBlockComment(body, i+2)

				continue
			}

			i++
		case ';':
			if off := fileOff(i); off >= 0 {
				out.semicolons = append(out.semicolons, off)
			}

			tracker.onSemicolon()

			i++
		default:
			if isSQLWordStart(body[i]) {
				end := i + 1
				for end < len(body) && isSQLWordPart(body[end]) {
					end++
				}

				tracker.onWord(body, i, end, fileOff(i))

				i = end

				continue
			}

			i++
		}
	}

	tracker.finishStatement()
}

// In a query tag, skip embedded CFML without scanning its attributes as SQL.
// Otherwise the less-than sign is an ordinary SQL operator.
func advanceSQLMarkup(body string, i int, inTag bool) int {
	if !inTag {
		return i + 1
	}

	if strings.HasPrefix(body[i:], "<!---") {
		return parser.SkipCFMLComment(body, i)
	}

	if isCFQueryEmbeddedTag(body, i) {
		if end := skipTag(body, i); end > i {
			return end
		}
	}

	return i + 1
}

func startsSQLArray(body string, bracket int) bool {
	const keyword = "array"

	end := bracket
	for end > 0 && lex.IsRegexpSpace(body[end-1]) {
		end--
	}

	start := end - len(keyword)

	return start >= 0 && lex.AtWordBoundary(body, start) && strings.EqualFold(body[start:end], keyword)
}

var cfQueryEmbeddedTags = map[string]bool{
	"cfabort":               true,
	"cfassociate":           true,
	"cfbreak":               true,
	"cfcase":                true,
	"cfcatch":               true,
	"cfcontinue":            true,
	"cfdefaultcase":         true,
	"cfdump":                true,
	"cfelse":                true,
	"cfelseif":              true,
	"cfexit":                true,
	"cffinally":             true,
	"cfif":                  true,
	"cfinclude":             true,
	"cflog":                 true,
	"cfloop":                true,
	"cfmodule":              true,
	"cfoutput":              true,
	"cfparam":               true,
	"cfprocessingdirective": true,
	"cfprocparam":           true,
	"cfqueryparam":          true,
	"cfrethrow":             true,
	"cfreturn":              true,
	"cfsavecontent":         true,
	"cfscript":              true,
	"cfset":                 true,
	"cfsetting":             true,
	"cfswitch":              true,
	"cfthrow":               true,
	"cftry":                 true,
}

// isCFQueryEmbeddedTag reports whether s[i:] starts a `<cf...>` or `</cf...>`
// tag (not a SQL comparison operator like `a<b` or `x<cfid`).
func isCFQueryEmbeddedTag(s string, i int) bool {
	nameStart := i + 1
	if nameStart < len(s) && s[nameStart] == '/' {
		nameStart++
	}

	if !lex.HasPrefixFold(s[nameStart:], "cf") {
		return false
	}

	nameEnd := nameStart + 2
	for nameEnd < len(s) && (isASCIIAlpha(s[nameEnd]) || s[nameEnd] == '_') {
		nameEnd++
	}

	if nameEnd == nameStart+2 || nameEnd >= len(s) {
		return false
	}

	switch s[nameEnd] {
	case ' ', '\t', '\r', '\n', '>', '/':
	default:
		return false
	}

	lower := strings.ToLower(s[nameStart:nameEnd])

	return cfQueryEmbeddedTags[lower] || strings.HasPrefix(lower, "cf_")
}

func isASCIIAlpha(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// skipSQLQuoted advances past a SQL single-quoted string or double/backtick
// quoted identifier starting at start, handling doubled quote escapes, `#expr#`
// interpolations, and embedded CFML comments/tags when inTag is true.
func skipSQLQuoted(s string, start int, quote byte, inTag bool) int {
	for i := start + 1; i < len(s); {
		c := s[i]

		if inTag && c == '<' {
			if strings.HasPrefix(s[i:], "<!---") {
				i = parser.SkipCFMLComment(s, i)

				continue
			}

			if isCFQueryEmbeddedTag(s, i) {
				if end := skipTag(s, i); end > i {
					i = end

					continue
				}
			}
		}

		if c == '#' {
			if i+1 < len(s) && s[i+1] == '#' {
				i += 2

				continue
			}

			if end := hashExprEnd(s, i+1); end >= 0 {
				i = end + 1

				continue
			}
		}

		if c == quote {
			if i+1 < len(s) && s[i+1] == quote {
				i += 2

				continue
			}

			return i + 1
		}

		i++
	}

	return len(s)
}

func skipSQLLineComment(s string, i int) int {
	for i < len(s) && s[i] != '\n' {
		i++
	}

	return i
}

func skipSQLBlockComment(s string, i int) int {
	for i+1 < len(s) {
		if s[i] == '*' && s[i+1] == '/' {
			return i + 2
		}

		i++
	}

	return len(s)
}
