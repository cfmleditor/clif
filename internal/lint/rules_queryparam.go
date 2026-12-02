package lint

import (
	"fmt"
	"regexp"
	"strings"
	"sync"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/parser"
)

func init() {
	registerQueryParamRules(DefaultRegistry)
}

func registerQueryParamRules(reg *Registry) {
	reg.Register(Rule{
		Code:            "CFQUERYPARAM_REQ",
		DefaultSeverity: "WARNING",
		Check:           checkCFQueryParamReq,
	})
	reg.Register(Rule{
		Code:            "QUERYPARAM_REQ",
		DefaultSeverity: "WARNING",
		Check:           checkQueryParamReq,
	})
}

type queryParamMatcher struct {
	allowVarRe  *regexp.Regexp
	allowLineTm string
	// safeVars, when set, exempts a variable the code only ever assigns
	// literals or loop counters (see safeVarAnalyzer). nil when
	// QueryParamChecker.inferSafeVariables is "false".
	safeVars *safeVarAnalyzer
	// trusted holds QueryParamChecker.trustedFunctions: calls whose result
	// may be interpolated into SQL (see trustedCalls).
	trusted *trustedCalls
}

// compiledAllowVarCache caches compiled QueryParamChecker.allowVariableExpression
// regexes across files so a project-wide regex is compiled once per process.
var compiledAllowVarCache sync.Map // string -> *regexp.Regexp (or nil on invalid pattern)

func compileCachedRegexp(pat string) *regexp.Regexp {
	if v, ok := compiledAllowVarCache.Load(pat); ok {
		re, _ := v.(*regexp.Regexp)

		return re
	}

	re, _ := regexp.Compile(pat)
	compiledAllowVarCache.Store(pat, re)

	return re
}

func newQueryParamMatcher(fc *FileContext) queryParamMatcher {
	var m queryParamMatcher

	rc := fc.RC
	m.trusted = newTrustedCalls(fc, rc.ParamList("QueryParamChecker.trustedFunctions"))

	if !strings.EqualFold(strings.TrimSpace(rc.ParamString("QueryParamChecker.inferSafeVariables")), "false") {
		m.safeVars = newSafeVarAnalyzer(fc)
		if m.trusted != nil {
			m.safeVars.trusted = m.trusted.trusted
		}
	}

	if rc == nil {
		return m
	}

	if pat := rc.ParamString("QueryParamChecker.allowVariableExpression"); pat != "" {
		m.allowVarRe = compileCachedRegexp(pat)
	}

	m.allowLineTm = rc.ParamString("QueryParamChecker.allowLineExpression")

	return m
}

func (m *queryParamMatcher) allowed(expr, lineText string) bool {
	if m.allowVarRe != nil && m.allowVarRe.MatchString(expr) {
		return true
	}

	if m.allowLineTm != "" {
		pat := strings.ReplaceAll(m.allowLineTm, "${variable}", regexp.QuoteMeta(expr))
		if re, err := regexp.Compile(pat); err == nil && re.MatchString(lineText) {
			return true
		}
	}

	return false
}

// exempt reports whether the analysis, rather than a regex parameter, shows
// expr at file offset off needs no <cfqueryparam>.
func (m *queryParamMatcher) exempt(expr string, off int) bool {
	if m.safeVars != nil && (m.safeVars.safe(expr, off) || safeBuiltinValue(expr)) {
		return true
	}

	return m.trusted != nil && m.trusted.trusted(expr, off)
}

func checkCFQueryParamReq(fc *FileContext) []report.Issue {
	src := fc.Text()
	if parser.IndexFold(src, "<cfquery") < 0 {
		return nil
	}

	matcher := newQueryParamMatcher(fc)
	lines := fc.Lines()

	var out []report.Issue

	openEnd := -1

	for _, tag := range fc.Tags("cfquery") {
		if !tag.Close {
			// Match QueryParamChecker: skip Query-of-Queries (`dbtype="query"`).
			if dbtype, ok := tag.Attr("dbtype"); ok && strings.EqualFold(strings.TrimSpace(dbtype), "query") {
				openEnd = -1

				continue
			}

			openEnd = tag.End

			continue
		}

		if openEnd < 0 || tag.Start <= openEnd {
			openEnd = -1

			continue
		}

		body := src[openEnd:tag.Start]
		out = append(out, scanQueryBodyHashes(fc, body, openEnd, lines, &matcher)...)
		openEnd = -1
	}

	return out
}

// scanQueryBodyHashes finds `#expr#` interpolations inside a <cfquery> body
// that are outside <cfqueryparam>, <cfprocparam>, and CFML comments.
func scanQueryBodyHashes(fc *FileContext, body string, baseOffset int, lines []string, matcher *queryParamMatcher) []report.Issue {
	var out []report.Issue

	lastGT := strings.LastIndexByte(body, '>')

	for i := 0; i < len(body); {
		switch body[i] {
		case '<':
			if strings.HasPrefix(body[i:], "<!---") {
				i = parser.SkipCFMLComment(body, i)

				continue
			}

			// Skip over any CFML/HTML tag (<cfqueryparam ...>, <cfif ...>, <cfloop ...>, etc.)
			// because attributes of <cfqueryparam value="#x#"> are parameterized.
			// Ignore SQL comparison operators (`a < b`, `a <= b`, `a <> b`) and
			// stop scanning once past the last '>' in the body.
			if i < lastGT && i+1 < len(body) && isQueryTagStart(body[i+1]) {
				if end := skipTag(body, i); end > i {
					i = end

					continue
				}
			}

			i++
		case '#':
			// Escaped literal `##`.
			if i+1 < len(body) && body[i+1] == '#' {
				i += 2

				continue
			}

			closeIdx := hashExprEnd(body, i+1) - (i + 1)
			if closeIdx < 0 {
				return out
			}

			expr := strings.TrimSpace(body[i+1 : i+1+closeIdx])
			off := baseOffset + i
			lineNum, _ := fc.Pos1(off)

			lineText := ""
			if lineNum-1 >= 0 && lineNum-1 < len(lines) {
				lineText = lines[lineNum-1]
			}

			if expr != "" && !matcher.allowed(expr, lineText) && !matcher.exempt(expr, off) {
				msg := fmt.Sprintf("<cfquery> should use <cfqueryparam> for variable '%s'.", expr)
				out = append(out, fc.IssueAt(off, msg, expr))
			}

			i += closeIdx + 2
		default:
			i++
		}
	}

	return out
}

// hashExprEnd returns the index of the '#' closing the `#expr#` whose
// expression starts at start, or -1 when there is none.
//
// A '#' inside one of the expression's string literals does not close it:
// `#helper(value="#arguments.x#")#` is one expression, not the three
// fragments `helper(value="`, `arguments.x` and `")` that cutting at each
// '#' gave. When the quotes never balance (text that is not really an
// expression), it falls back to the next '#', as before.
func hashExprEnd(s string, start int) int {
	if end := scanHashExpr(s, start, 0); end >= 0 {
		return end
	}

	if idx := strings.IndexByte(s[start:], '#'); idx >= 0 {
		return start + idx
	}

	return -1
}

// maxHashNesting bounds the `"#..."#..."#"` recursion so pathological input
// cannot exhaust the stack; real code nests two or three levels at most.
const maxHashNesting = 16

// scanHashExpr scans a CFML expression from i up to its closing '#', skipping
// string literals (and the `#expr#` interpolations inside them). It returns
// that '#”s index, or -1 when the expression does not close cleanly.
func scanHashExpr(s string, i, depth int) int {
	if depth > maxHashNesting {
		return -1
	}

	for i < len(s) {
		switch c := s[i]; c {
		case '#':
			return i
		case '"', '\'':
			end := scanHashString(s, i+1, c, depth)
			if end < 0 {
				return -1
			}

			i = end
		default:
			i++
		}
	}

	return -1
}

// scanHashString scans a string literal opened by quote just before i and
// returns the index after its closing quote, or -1. A doubled quote is an
// escaped quote, `##` a literal '#', and `#expr#` an interpolation.
func scanHashString(s string, i int, quote byte, depth int) int {
	for i < len(s) {
		switch c := s[i]; c {
		case quote:
			if i+1 < len(s) && s[i+1] == quote {
				i += 2

				continue
			}

			return i + 1
		case '#':
			if i+1 < len(s) && s[i+1] == '#' {
				i += 2

				continue
			}

			end := scanHashExpr(s, i+1, depth+1)
			if end < 0 {
				return -1
			}

			i = end + 1
		case '\n':
			// A string literal left open to the end of the line is an
			// apostrophe in SQL text, not a string: give up and fall back.
			return -1
		default:
			i++
		}
	}

	return -1
}

func isQueryTagStart(c byte) bool {
	return c == '/' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func skipTag(s string, start int) int {
	if start >= len(s) || s[start] != '<' {
		return start
	}

	// A CF tag's value may hold an expression whose string uses the value's
	// own quote: value="#ListQualify(x,"'")#".
	if lex.HasPrefixFold(s[start:], "<cf") {
		if end := parser.CFTagEnd(s[start:]); end > 0 {
			return start + end + 1
		}
	}

	var quote byte

	for i := start + 1; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}

			continue
		}

		if c == '"' || c == '\'' {
			quote = c

			continue
		}

		if c == '>' {
			return i + 1
		}
	}

	return start
}

func checkQueryParamReq(fc *FileContext) []report.Issue {
	src := fc.Text()
	if parser.IndexFold(src, "queryExecute") < 0 && parser.IndexFold(src, "setSQL") < 0 {
		return nil
	}

	matcher := newQueryParamMatcher(fc)
	lines := fc.Lines()

	var out []report.Issue

	for _, r := range fc.Regions() {
		if r.Kind != parser.RegionScript {
			continue
		}

		sc := parser.NewSourceScanner(r.Text)

		for cur := sc.NextSkipComments(); cur.Kind != parser.TokEOF; cur = sc.NextSkipComments() {
			if cur.Kind != parser.TokIdent {
				continue
			}

			if !strings.EqualFold(cur.Value, "queryExecute") && !strings.EqualFold(cur.Value, "setSQL") {
				continue
			}

			if lp := sc.NextSkipComments(); lp.Kind != parser.TokLParen {
				continue
			}

			str := sc.NextSkipComments()
			if str.Kind != parser.TokString {
				continue
			}

			// Scan `#expr#` inside the SQL string literal. Report at most once
			// per setSQL/queryExecute call at the call site to match CFLint's QUERYPARAM_REQ.
			if issues := scanQueryBodyHashes(fc, str.Value, r.Offset+str.Offset, lines, &matcher); len(issues) > 0 {
				out = append(out, fc.IssueAt(r.Offset+cur.Offset, fmt.Sprintf("setSql/queryExecute '%s' should use query parameters.", cur.Value), cur.Value))
			}
		}
	}

	return out
}
