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
	allowVarRe     *regexp.Regexp
	allowLineTm    string
	allowLineRe    *regexp.Regexp
	allowLineCache map[string]*regexp.Regexp
	// safeVars, when set, exempts a variable the code only ever assigns
	// literals or loop counters (see safeVarAnalyzer). nil when
	// QueryParamChecker.inferSafeVariables is "false".
	safeVars *safeVarAnalyzer
	// trusted holds QueryParamChecker.trustedFunctions: calls whose result
	// may be interpolated into SQL (see trustedCalls).
	trusted *trustedCalls
}

// compiledAllowVarCache caches compiled QueryParamChecker regexes across files
// so a project-wide pattern is compiled once per process, bounded so repeated
// .cflintrc edits in a long-lived server cannot grow it without limit.
const maxCompiledAllowVarCache = 256

var compiledAllowVarCache = struct {
	mu      sync.RWMutex
	entries map[string]*regexp.Regexp
}{}

func compileCachedRegexp(pat string) *regexp.Regexp {
	compiledAllowVarCache.mu.RLock()
	re, ok := compiledAllowVarCache.entries[pat]
	compiledAllowVarCache.mu.RUnlock()

	if ok {
		return re
	}

	re, _ = regexp.Compile(pat)

	compiledAllowVarCache.mu.Lock()
	if compiledAllowVarCache.entries == nil {
		compiledAllowVarCache.entries = make(map[string]*regexp.Regexp, 16)
	} else if _, exists := compiledAllowVarCache.entries[pat]; !exists && len(compiledAllowVarCache.entries) >= maxCompiledAllowVarCache {
		compiledAllowVarCache.entries = make(map[string]*regexp.Regexp, 16)
	}

	compiledAllowVarCache.entries[pat] = re
	compiledAllowVarCache.mu.Unlock()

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

	if tmpl := rc.ParamString("QueryParamChecker.allowLineExpression"); tmpl != "" {
		if strings.Contains(tmpl, "${variable}") {
			m.allowLineTm = tmpl
		} else {
			m.allowLineRe = compileCachedRegexp(tmpl)
		}
	}

	return m
}

func (m *queryParamMatcher) allowed(expr, lineText string) bool {
	if m.allowVarRe != nil && m.allowVarRe.MatchString(expr) {
		return true
	}

	if m.allowLineRe != nil && m.allowLineRe.MatchString(lineText) {
		return true
	}

	if m.allowLineTm != "" {
		re, ok := m.allowLineCache[expr]
		if !ok {
			if m.allowLineCache == nil {
				m.allowLineCache = make(map[string]*regexp.Regexp)
			}

			pat := strings.ReplaceAll(m.allowLineTm, "${variable}", regexp.QuoteMeta(expr))
			re = compileCachedRegexp(pat)
			m.allowLineCache[expr] = re
		}

		if re != nil && re.MatchString(lineText) {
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
	queries := fc.scriptQueries()

	if len(queries) == 0 && parser.IndexFold(src, "<cfquery") < 0 {
		return nil
	}

	matcher := newQueryParamMatcher(fc)
	lines := fc.Lines()

	var out []report.Issue

	openEnd := -1
	prefixes := importedTagPrefixes(fc, src)

	for _, q := range queries {
		if !queriesQueries(q.Head) {
			out = append(out, scanQueryBodyHashes(fc, src[q.Start:q.End], q.Start, lines, &matcher, prefixes)...)
		}
	}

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
		out = append(out, scanQueryBodyHashes(fc, body, openEnd, lines, &matcher, prefixes)...)
		openEnd = -1
	}

	return out
}

// scanQueryBodyHashes finds `#expr#` interpolations inside a <cfquery> body
// that are outside <cfqueryparam>, <cfprocparam>, and CFML comments.
func scanQueryBodyHashes(fc *FileContext, body string, baseOffset int, lines []string, matcher *queryParamMatcher, prefixes map[string]bool) []report.Issue {
	var out []report.Issue

	lastGT := strings.LastIndexByte(body, '>')

	for i := 0; i < len(body); {
		switch body[i] {
		case '<':
			if strings.HasPrefix(body[i:], "<!---") {
				i = parser.SkipCFMLComment(body, i)

				continue
			}

			// Skip a CF tag: a value="#x#" of <cfqueryparam> is parameterised.
			// Any other '<' is SQL's, HTML in a string literal included. Stop
			// looking once past the last '>' in the body.
			if i < lastGT && opensQueryTag(body, i, prefixes) {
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
// expression starts at start, or -1 when there is none (parser.TextHashExprEnd).
func hashExprEnd(s string, start int) int {
	return parser.TextHashExprEnd(s, start-1)
}

// forEachHashExpr calls fn with each #...# expression in text and its offset, a
// ## being a literal hash. Expressions inside an expression's strings are
// passed too, after it: callers tokenise what they are given, and would not
// look inside a string.
func forEachHashExpr(text string, fn func(expr string, off int)) {
	for i := 0; i < len(text); {
		open := strings.IndexByte(text[i:], '#')
		if open < 0 {
			return
		}

		open += i
		if open+1 < len(text) && text[open+1] == '#' {
			i = open + 2

			continue
		}

		end := hashExprEnd(text, open+1)
		if end < 0 {
			return
		}

		if expr := text[open+1 : end]; strings.TrimSpace(expr) != "" {
			fn(expr, open+1)

			if strings.IndexByte(expr, '#') >= 0 {
				forEachHashExpr(expr, func(inner string, off int) { fn(inner, open+1+off) })
			}
		}

		i = end + 1
	}
}

// opensQueryTag reports whether s[i:] starts a tag the server runs inside a
// query: a CF tag, its closing tag, or one of an imported prefix (<x:tag>).
// Any other '<' is SQL's, XML in a string literal included.
func opensQueryTag(s string, i int, prefixes map[string]bool) bool {
	if isCFQueryEmbeddedTag(s, i) {
		return true
	}

	start := i + 1
	if start < len(s) && s[start] == '/' {
		start++
	}

	end := start
	for end < len(s) && lex.IsWord(s[end]) {
		end++
	}

	return end+1 < len(s) && s[end] == ':' && lex.IsWordStart(s[end+1]) && prefixes[strings.ToLower(s[start:end])]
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

	if end := parser.ReadMarkupTag(s, start+1, nil); end >= 0 {
		return end + 1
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
			if issues := scanQueryBodyHashes(fc, str.Value, r.Offset+str.Offset, lines, &matcher, nil); len(issues) > 0 {
				out = append(out, fc.IssueAt(r.Offset+cur.Offset, fmt.Sprintf("setSql/queryExecute '%s' should use query parameters.", cur.Value), cur.Value))
			}
		}
	}

	return out
}
