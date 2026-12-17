package lint

import (
	"fmt"
	"strings"

	"github.com/cfmleditor/clif/internal/docs"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/parser"
)

func init() {
	registerSecurityXSSRules(DefaultRegistry)
}

func registerSecurityXSSRules(reg *Registry) {
	reg.Register(Rule{
		Code:            "XSS_WRONG_ENCODING_CONTEXT",
		DefaultSeverity: "WARNING",
		Check:           checkXSSWrongEncodingContext,
		OptIn:           true,
	})
	reg.Register(Rule{
		Code:            "LEGACY_XSS_ENCODER",
		DefaultSeverity: "INFO",
		Check:           checkLegacyXSSEncoder,
		OptIn:           true,
	})
}

// ---------------------------------------------------------------------------
// 1. LEGACY_XSS_ENCODER (OptIn)
// ---------------------------------------------------------------------------

var legacyXSSEncoders = map[string]string{
	"htmleditformat":   "encodeForHTML() (or encodeForHTMLAttribute() inside HTML attributes)",
	"htmlcodeformat":   "encodeForHTML()",
	"jsstringformat":   "encodeForJavaScript()",
	"urlencodedformat": "encodeForURL()",
}

func checkLegacyXSSEncoder(fc *FileContext) []report.Issue {
	var out []report.Issue

	forEachCodeCall(fc, false, func(name string, offset int, _ string, _ bool) {
		replacement, ok := legacyXSSEncoders[strings.ToLower(name)]
		if !ok {
			return
		}

		msg := fmt.Sprintf("Legacy encoder %s() has incomplete escaping; prefer ESAPI %s.", name, replacement)
		out = append(out, fc.IssueAt(offset, msg, name))
	})

	return out
}

// ---------------------------------------------------------------------------
// 2. XSS_WRONG_ENCODING_CONTEXT (OptIn)
// ---------------------------------------------------------------------------

type xssOutputKind int

const (
	xssCtxHTMLBody xssOutputKind = iota
	xssCtxScript
	xssCtxStyle
	xssCtxAttrEvent
	xssCtxAttrStyle
	xssCtxAttrURLQuery
	xssCtxAttrURL
	xssCtxAttrUnquoted
	xssCtxAttrSingleQuoted
	xssCtxAttrDoubleQuoted
)

type xssContextInfo struct {
	kind       xssOutputKind
	attrName   string
	attrPrefix string
}

func checkXSSWrongEncodingContext(fc *FileContext) []report.Issue {
	src := fc.Text()
	if parser.IndexFold(src, "<cfoutput") < 0 || !hasAnyXSSEncoderName(src) {
		return nil
	}

	return scanXSSOutputContexts(fc, src)
}

func hasAnyXSSEncoderName(src string) bool {
	return parser.IndexFold(src, "encodefor") >= 0 ||
		parser.IndexFold(src, "htmleditformat") >= 0 ||
		parser.IndexFold(src, "htmlcodeformat") >= 0 ||
		parser.IndexFold(src, "jsstringformat") >= 0
}

// scanXSSOutputContexts walks the file tracking <cfoutput> nesting as well as
// HTML/script/style/attribute context across <cfoutput> boundaries (e.g.
// `<script>var x = '<cfoutput>#encodeForJavaScript(v)#</cfoutput>';</script>`).
func scanXSSOutputContexts(fc *FileContext, body string) []report.Issue {
	var out []report.Issue

	n := len(body)
	i := 0
	state := xssScanState{}

	for i < n {
		// CFML comment <!--- ... --->
		if strings.HasPrefix(body[i:], "<!---") {
			i = skipCFMLComment(body, i)

			continue
		}

		// HTML comment <!-- ... -->
		if !state.inScript && !state.inStyle && strings.HasPrefix(body[i:], "<!--") {
			end := strings.Index(body[i+4:], "-->")
			if end < 0 {
				break
			}

			i += 4 + end + 3

			continue
		}

		if body[i] == '<' && i+1 < n {
			nextIdx, tagOut, handled := scanXSSMarkupTag(fc, body, i, &state)
			if handled {
				out = append(out, tagOut...)
				i = nextIdx

				continue
			}
		}

		if state.cfoutputDepth > 0 && body[i] == '#' {
			if i+1 < n && body[i+1] == '#' {
				i += 2

				continue
			}

			expr, nextIdx, ok := readHashInterp(body, i)
			if ok {
				ctx := xssContextInfo{kind: xssCtxHTMLBody}
				if state.inScript {
					ctx.kind = xssCtxScript
				} else if state.inStyle {
					ctx.kind = xssCtxStyle
				}

				if issue, bad := evaluateEncoderForContext(fc, i, expr, ctx); bad {
					out = append(out, issue)
				}

				i = nextIdx

				continue
			}
		}

		i++
	}

	return out
}

type xssScanState struct {
	cfoutputDepth int
	inScript      bool
	inStyle       bool
}

func skipCFMLComment(body string, start int) int {
	n := len(body)
	depth := 1
	i := start + 5

	for i < n && depth > 0 {
		switch {
		case strings.HasPrefix(body[i:], "<!---"):
			depth++
			i += 5
		case strings.HasPrefix(body[i:], "--->"):
			depth--
			i += 4
		default:
			i++
		}
	}

	return i
}

func readHashInterp(body string, start int) (string, int, bool) {
	n := len(body)
	j := start + 1
	depth := 0

	for j < n {
		c := body[j]
		if c == '\n' {
			return "", start + 1, false
		}

		if c == '"' || c == '\'' {
			q := c
			j++

			for j < n && body[j] != '\n' {
				if body[j] == q {
					if j+1 < n && body[j+1] == q {
						j += 2

						continue
					}

					j++

					break
				}

				j++
			}

			continue
		}

		switch {
		case c == '(':
			depth++
		case c == ')' && depth > 0:
			depth--
		case c == '#' && depth == 0:
			return body[start+1 : j], j + 1, true
		}

		j++
	}

	return "", start + 1, false
}

// scanXSSMarkupTag handles `<tag ...>` or `</tag>` while tracking <cfoutput>,
// <cfscript>, <script>, and <style> state across the file.
func scanXSSMarkupTag(fc *FileContext, body string, start int, state *xssScanState) (int, []report.Issue, bool) {
	n := len(body)
	pos := start + 1
	closing := false

	if pos < n && body[pos] == '/' {
		closing = true
		pos++
	}

	nameStart := pos
	for pos < n && isMarkupNameChar(body[pos]) {
		pos++
	}

	if pos == nameStart {
		return start + 1, nil, false
	}

	tagName := strings.ToLower(body[nameStart:pos])

	// Track <cfoutput> / </cfoutput> even inside <script> or <style>.
	if tagName == "cfoutput" {
		end := findTagClose(body, pos)

		if closing {
			if state.cfoutputDepth > 0 {
				state.cfoutputDepth--
			}
		} else {
			state.cfoutputDepth++
		}

		return end, nil, true
	}

	// CFML tags inside <script>/<style> are server-side statements, not
	// JavaScript or CSS text.
	// Only a real tag counts: `i<cfg.length` is a comparison.
	if (state.inScript || state.inStyle) && isCFMLTagAt(body, pos, tagName) {
		return findTagClose(body, pos), nil, true
	}

	if state.inScript {
		if closing && tagName == "script" {
			gt := strings.IndexByte(body[pos:], '>')
			state.inScript = false

			if gt < 0 {
				return n, nil, true
			}

			return pos + gt + 1, nil, true
		}

		return start + 1, nil, false
	}

	if state.inStyle {
		if closing && tagName == "style" {
			gt := strings.IndexByte(body[pos:], '>')
			state.inStyle = false

			if gt < 0 {
				return n, nil, true
			}

			return pos + gt + 1, nil, true
		}

		return start + 1, nil, false
	}

	// Skip <cfscript>...</cfscript> blocks so `<` comparisons are not parsed as tags.
	if !closing && tagName == "cfscript" {
		end := skipUntilCloseTag(body, findTagClose(body, pos), "</cfscript>")

		return end, nil, true
	}

	// Skip other CFML tags (<cfset>, <cfif>, etc.) without treating their attributes as HTML.
	if strings.HasPrefix(tagName, "cf") {
		return findTagClose(body, pos), nil, true
	}

	if closing {
		return findTagClose(body, pos), nil, true
	}

	end, selfClosing, out := scanHTMLTagAttributesForXSS(fc, body, pos, state.cfoutputDepth)

	if !selfClosing {
		switch tagName {
		case "script":
			// Only JavaScript bodies are script context; a template or JSON
			// block is text.
			typeAttr, hasType := markupTagAttr(strings.TrimSuffix(strings.TrimSpace(body[pos:end]), ">"), "type")
			state.inScript = !hasType || isJSScriptType(typeAttr)
		case "style":
			state.inStyle = true
		}
	}

	return end, out, true
}

// isCFMLTagAt reports whether the tag name ending at body[nameEnd] is a CFML
// tag: a custom tag or a documented one, followed by what may follow a tag
// name, which `i<cfc.length` is not.
func isCFMLTagAt(body string, nameEnd int, name string) bool {
	custom := strings.HasPrefix(name, "cf_") || strings.HasPrefix(name, "cfx_")
	if _, ok := docs.LookupTag(name); (!ok && !custom) || nameEnd >= len(body) {
		return false
	}

	return strings.IndexByte(" \t\r\n>/", body[nameEnd]) >= 0
}

func skipUntilCloseTag(body string, from int, closeTagLower string) int {
	lower := strings.ToLower(body[from:])
	idx := strings.Index(lower, closeTagLower)

	if idx < 0 {
		return len(body)
	}

	return from + idx + len(closeTagLower)
}

func findTagClose(body string, pos int) int {
	n := len(body)
	for pos < n {
		c := body[pos]
		if c == '"' || c == '\'' {
			q := c

			pos++
			for pos < n && body[pos] != q {
				pos++
			}

			if pos < n {
				pos++
			}

			continue
		}

		if c == '>' {
			return pos + 1
		}

		pos++
	}

	return n
}

func scanHTMLTagAttributesForXSS(fc *FileContext, body string, pos, cfoutputDepth int) (int, bool, []report.Issue) {
	var out []report.Issue

	n := len(body)
	selfClosing := false

	for pos < n {
		pos = lex.SkipSpace(body, pos)
		if pos >= n {
			break
		}

		if body[pos] == '>' {
			return pos + 1, selfClosing, out
		}

		if body[pos] == '/' && pos+1 < n && body[pos+1] == '>' {
			return pos + 2, true, out
		}

		// An embedded CFML tag (`<cfif x>checked</cfif>`) is not the end of
		// the HTML tag; step over it and keep reading attributes.
		if body[pos] == '<' && pos+1 < n {
			rest := body[pos+1:]
			if lex.HasPrefixFold(rest, "cf") || lex.HasPrefixFold(rest, "/cf") {
				pos = findTagClose(body, pos+1)

				continue
			}
		}

		attrStart := pos
		for pos < n && isMarkupNameChar(body[pos]) {
			pos++
		}

		if pos == attrStart {
			pos++

			continue
		}

		attrName := strings.ToLower(body[attrStart:pos])
		pos = lex.SkipSpace(body, pos)

		if pos >= n || body[pos] != '=' {
			continue
		}

		pos = lex.SkipSpace(body, pos+1)
		if pos >= n {
			break
		}

		var (
			quote  byte
			valEnd int
		)

		valStart := pos

		if body[pos] == '"' || body[pos] == '\'' {
			quote = body[pos]
			valStart = pos + 1

			pos++
			for pos < n && body[pos] != quote {
				pos++
			}

			valEnd = pos
			if pos < n {
				pos++
			}
		} else {
			for pos < n && !isASCIIWhitespace(body[pos]) && body[pos] != '>' {
				if body[pos] == '/' && pos+1 < n && body[pos+1] == '>' {
					break
				}

				pos++
			}

			valEnd = pos
		}

		out = append(out, scanAttrValueForXSS(fc, body, attrName, quote, valStart, valEnd, cfoutputDepth)...)
	}

	return n, selfClosing, out
}

func scanAttrValueForXSS(
	fc *FileContext,
	body string,
	attrName string,
	quote byte,
	valStart int,
	valEnd int,
	cfoutputDepth int,
) []report.Issue {
	var out []report.Issue

	val := body[valStart:valEnd]
	depth := cfoutputDepth

	for i := 0; i < len(val); {
		if val[i] == '<' {
			restLower := strings.ToLower(val[i:])
			if strings.HasPrefix(restLower, "<cfoutput") {
				depth++
				i = findTagClose(val, i+9)

				continue
			}

			if strings.HasPrefix(restLower, "</cfoutput") {
				if depth > 0 {
					depth--
				}

				i = findTagClose(val, i+10)

				continue
			}
		}

		if depth > 0 && val[i] == '#' {
			if i+1 < len(val) && val[i+1] == '#' {
				i += 2

				continue
			}

			expr, nextIdx, ok := readHashInterp(val, i)
			if ok {
				ctx := classifyAttrXSSContext(attrName, quote, val[:i])
				if issue, bad := evaluateEncoderForContext(fc, valStart+i, expr, ctx); bad {
					out = append(out, issue)
				}

				i = nextIdx

				continue
			}
		}

		i++
	}

	return out
}

func classifyAttrXSSContext(attrName string, quote byte, prefix string) xssContextInfo {
	ctx := xssContextInfo{
		attrName:   attrName,
		attrPrefix: prefix,
	}

	switch {
	case len(attrName) > 2 && strings.HasPrefix(attrName, "on"):
		ctx.kind = xssCtxAttrEvent
	case attrName == "style":
		ctx.kind = xssCtxAttrStyle
	case attrName == "href" || attrName == "src" || attrName == "action" || attrName == "formaction":
		if strings.ContainsRune(prefix, '?') {
			ctx.kind = xssCtxAttrURLQuery
		} else {
			ctx.kind = xssCtxAttrURL
		}
	case quote == 0:
		ctx.kind = xssCtxAttrUnquoted
	case quote == '\'':
		ctx.kind = xssCtxAttrSingleQuoted
	default:
		ctx.kind = xssCtxAttrDoubleQuoted
	}

	return ctx
}

// outermostXSSEncoder returns the lowercase name of the outermost ESAPI or
// legacy XSS encoder wrapping expr (e.g. "encodeforhtml"), or "" if none.
func outermostXSSEncoder(expr string) string {
	s := strings.TrimSpace(expr)
	if s == "" {
		return ""
	}

	end := 0
	for end < len(s) && lex.IsIdent(s[end]) {
		end++
	}

	if end == 0 {
		return ""
	}

	lparen := lex.SkipSpace(s, end)
	if lparen >= len(s) || s[lparen] != '(' {
		return ""
	}

	name := strings.ToLower(s[:end])
	switch name {
	case "encodeforhtml", "encodeforhtmlattribute", "encodeforjavascript",
		"encodeforurl", "encodeforcss", "encodeforxml", "encodeforxmlattribute",
		"htmleditformat", "htmlcodeformat", "jsstringformat", "urlencodedformat":
		return name
	default:
		return ""
	}
}

func evaluateEncoderForContext(fc *FileContext, offset int, expr string, ctx xssContextInfo) (report.Issue, bool) {
	enc := outermostXSSEncoder(expr)
	if enc == "" {
		return report.Issue{}, false
	}

	lowerExpr := strings.ToLower(expr)

	switch ctx.kind {
	case xssCtxScript:
		if isHTMLOrXMLEncoder(enc) {
			msg := fmt.Sprintf("Wrong XSS encoding context: %s() inside <script> does not escape JavaScript string metacharacters. Use encodeForJavaScript() instead.", enc)

			return fc.IssueAt(offset, msg, enc), true
		}

	case xssCtxStyle, xssCtxAttrStyle:
		if isHTMLOrXMLEncoder(enc) || enc == "encodeforjavascript" || enc == "jsstringformat" {
			msg := fmt.Sprintf("Wrong XSS encoding context: %s() inside CSS style context. Use encodeForCSS() instead.", enc)

			return fc.IssueAt(offset, msg, enc), true
		}

	case xssCtxAttrEvent:
		if isHTMLOrXMLEncoder(enc) && !strings.Contains(lowerExpr, "encodeforjavascript(") && !strings.Contains(lowerExpr, "jsstringformat(") {
			msg := fmt.Sprintf("Wrong XSS encoding context: %s() inside %s event handler does not escape JavaScript metacharacters. Use encodeForJavaScript() (or encodeForHTMLAttribute(encodeForJavaScript(...))).", enc, ctx.attrName)

			return fc.IssueAt(offset, msg, enc), true
		}

	case xssCtxAttrURLQuery:
		if isHTMLOrXMLEncoder(enc) && !strings.Contains(lowerExpr, "encodeforurl(") && !strings.Contains(lowerExpr, "urlencodedformat(") {
			msg := fmt.Sprintf("Wrong XSS encoding context: %s() inside %s query parameter does not percent-encode URL delimiters. Use encodeForURL() instead.", enc, ctx.attrName)

			return fc.IssueAt(offset, msg, enc), true
		}

		if enc == "encodeforjavascript" || enc == "jsstringformat" {
			msg := fmt.Sprintf("Wrong XSS encoding context: %s() inside %s URL attribute. Use encodeForURL() instead.", enc, ctx.attrName)

			return fc.IssueAt(offset, msg, enc), true
		}

	case xssCtxAttrURL:
		if (enc == "encodeforjavascript" || enc == "jsstringformat") && !strings.HasPrefix(strings.ToLower(strings.TrimSpace(ctx.attrPrefix)), "javascript:") {
			msg := fmt.Sprintf("Wrong XSS encoding context: %s() inside %s URL attribute. Use encodeForURL() or encodeForHTMLAttribute() instead.", enc, ctx.attrName)

			return fc.IssueAt(offset, msg, enc), true
		}

	case xssCtxAttrUnquoted:
		if enc == "encodeforhtml" || enc == "htmleditformat" || enc == "htmlcodeformat" {
			msg := fmt.Sprintf("Wrong XSS encoding context: %s() in unquoted HTML attribute %s does not escape spaces. Quote the attribute and use encodeForHTMLAttribute().", enc, ctx.attrName)

			return fc.IssueAt(offset, msg, enc), true
		}

	case xssCtxAttrSingleQuoted:
		if enc == "htmleditformat" || enc == "htmlcodeformat" {
			msg := fmt.Sprintf("Wrong XSS encoding context: %s() in single-quoted HTML attribute %s does not escape single quotes. Use encodeForHTMLAttribute() instead.", enc, ctx.attrName)

			return fc.IssueAt(offset, msg, enc), true
		}

	case xssCtxHTMLBody:
		if enc == "encodeforjavascript" || enc == "jsstringformat" {
			msg := fmt.Sprintf("Wrong XSS encoding context: %s() in HTML body renders JavaScript escapes literally. Use encodeForHTML() instead.", enc)

			return fc.IssueAt(offset, msg, enc), true
		}

	case xssCtxAttrDoubleQuoted:
		// Double-quoted HTML attributes safely accept encodeForHTML/encodeForHTMLAttribute.
	}

	return report.Issue{}, false
}

func isHTMLOrXMLEncoder(enc string) bool {
	switch enc {
	case "encodeforhtml", "encodeforhtmlattribute", "encodeforxml", "encodeforxmlattribute",
		"htmleditformat", "htmlcodeformat":
		return true
	default:
		return false
	}
}

func isMarkupNameChar(c byte) bool {
	return lex.IsIdent(c) || c == '-' || c == ':'
}

func isASCIIWhitespace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n'
}
