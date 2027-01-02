package lint

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/parser"
)

func init() {
	registerExtraSecurityRules(DefaultRegistry)
}

func registerExtraSecurityRules(reg *Registry) {
	reg.Register(Rule{
		Code:            "INSECURE_FILE_UPLOAD",
		DefaultSeverity: "ERROR",
		Check:           checkInsecureFileUpload,
		OptIn:           true,
	})
	reg.Register(Rule{
		Code:            "UNSAFE_DYNAMIC_EVAL",
		DefaultSeverity: "ERROR",
		Check:           checkUnsafeDynamicEval,
		OptIn:           true,
	})
	reg.Register(Rule{
		Code:            "SSRF_CFHTTP",
		DefaultSeverity: "ERROR",
		Check:           checkSSRFCHttp,
		OptIn:           true,
	})
	reg.Register(Rule{
		Code:            "SSRF_CFHTTP_ARG",
		DefaultSeverity: "WARNING",
		Check:           checkSSRFCHttpArg,
		OptIn:           true,
	})
	reg.Register(Rule{
		Code:            "INSECURE_COOKIE",
		DefaultSeverity: "WARNING",
		Check:           checkInsecureCookie,
		OptIn:           true,
	})
	reg.Register(Rule{
		Code:            "WEAK_ENCRYPTION",
		DefaultSeverity: "WARNING",
		Check:           checkWeakEncryption,
		OptIn:           true,
	})
	reg.Register(Rule{
		Code:            "INSECURE_APP_SETTINGS",
		DefaultSeverity: "WARNING",
		Check:           checkInsecureAppSettings,
		OptIn:           true,
	})
	reg.Register(Rule{
		Code:            "UNSAFE_XML_PARSE",
		DefaultSeverity: "ERROR",
		Check:           checkUnsafeXMLParse,
		OptIn:           true,
	})
	reg.Register(Rule{
		Code:            "HARDCODED_SECRET",
		DefaultSeverity: "WARNING",
		Check:           checkHardcodedSecret,
		OptIn:           true,
	})
}

// ---------------------------------------------------------------------------
// Shared call & literal helpers for security and compatibility rules
// ---------------------------------------------------------------------------

// forEachCodeCall invokes fn for every cached CodeCall in the file. When
// allowMember is false, dotted member calls (obj.method()) are skipped.
func forEachCodeCall(fc *FileContext, allowMember bool, fn func(name string, offset int, argsText string, isMember bool)) {
	for _, c := range fc.CodeCalls() {
		if !allowMember && c.IsMember {
			continue
		}

		fn(c.Name, c.Offset, c.ArgsText, c.IsMember)
	}
}

// collectCodeCalls reads the file's calls (CodeCall) once per file.
func collectCodeCalls(fc *FileContext) []CodeCall {
	src := fc.Text()

	var out []CodeCall

	var scanChunk func(code string, baseOffset int)

	scanChunk = func(code string, baseOffset int) {
		sc := parser.NewScriptScanner(code)
		prev := parser.Token{Kind: parser.TokEOF}

		for {
			tok := nextCode(sc)
			if tok.Kind == parser.TokEOF {
				return
			}

			isMember := prev.Kind == parser.TokDot
			if tok.Kind == parser.TokIdent && peekCode(sc).Kind == parser.TokLParen {
				if argsText, ok := readBalancedParenText(code, tok.Offset+len(tok.Value)); ok {
					out = append(out, CodeCall{
						Name:      tok.Value,
						Offset:    baseOffset + tok.Offset,
						ArgsText:  argsText,
						ArgsStart: baseOffset + peekCode(sc).Offset + 1,
						IsMember:  isMember,
					})
				}
			}

			if tok.Kind == parser.TokString {
				forEachStringHashExpr(tok, func(expr string, off int) {
					scanChunk(expr, baseOffset+tok.Offset+off)
				})
			}

			prev = tok
		}
	}

	for _, reg := range fc.Regions() {
		if reg.Kind != parser.RegionScript {
			continue
		}

		scanChunk(reg.Text, reg.Offset)
	}

	textDepth := 0
	textStart := -1

	for _, tag := range fc.Tags() {
		// The tags whose text is read for #...#.
		if tag.Name == "cfoutput" || tag.Name == "cfquery" || tag.Name == "cfmail" {
			switch {
			case !tag.Close && !strings.HasSuffix(tag.Text(), "/>"):
				if textDepth == 0 {
					textStart = tag.End
				}

				textDepth++
			case tag.Close && textDepth > 0:
				textDepth--
				if textDepth == 0 && tag.Start > textStart {
					scanPoundExprs(src[textStart:tag.Start], textStart, scanChunk)
				}
			}
		}

		if tag.Close {
			continue
		}

		switch tag.Name {
		case "cfset", "cfif", "cfelseif", "cfreturn":
			exprStart := tag.Start + 1 + len(tag.Name)

			exprEnd := tag.End - 1
			if exprEnd > exprStart && src[exprEnd-1] == '/' {
				exprEnd--
			}

			if exprEnd > exprStart && exprEnd <= len(src) {
				scanChunk(src[exprStart:exprEnd], exprStart)
			}
		default:
			forEachHashExprOnce(src[tag.Start:min(tag.End, len(src))], func(expr string, off int) {
				scanChunk(expr, tag.Start+off)
			})
		}
	}

	// A tag in a block's text can be read with the text too.
	seen := make(map[int]bool, len(out))

	return slices.DeleteFunc(out, func(c CodeCall) bool {
		again := seen[c.Offset]
		seen[c.Offset] = true

		return again
	})
}

// scanPoundExprs scans `#expr#` interpolations inside a <cfoutput> body
// (skipping CFML comments, `##` escapes, `<cfscript>` blocks, and `<cf...>` tags)
// and passes each expression to fn.
func scanPoundExprs(body string, baseOffset int, fn func(code string, base int)) {
	n := len(body)
	i := 0

	for i < n {
		if strings.HasPrefix(body[i:], "<!---") {
			i = parser.SkipCFMLComment(body, i)

			continue
		}

		// Skip <cfscript> blocks and CFML tags inside <cfoutput> so script code
		// and <cfset>/<cfif> aren't double-scanned as #...# text.
		if next, ok := skipCFTagInOutput(body, i, false); ok {
			i = next

			continue
		}

		if body[i] == '#' {
			if i+1 < n && body[i+1] == '#' {
				i += 2

				continue
			}

			if j, _ := parser.HashExprEnd(body, i); j >= 0 {
				fn(body[i+1:j], baseOffset+i+1)
				i = j + 1

				continue
			}
		}

		i++
	}
}

// skipCFTagInOutput skips a `<cf...>` / `</cf...>` tag starting at body[i]
// using quote-aware parser.CFTagEnd. For `<cfscript>` (and `<cfquery>` when
// skipQuery is true), it skips the entire block up through its closing tag.
func skipCFTagInOutput(body string, i int, skipQuery bool) (int, bool) {
	n := len(body)
	if i >= n || body[i] != '<' {
		return i, false
	}

	isClose := i+1 < n && body[i+1] == '/'

	nameStart := i + 1
	if isClose {
		nameStart++
	}

	if nameStart+2 > n || (body[nameStart]|0x20) != 'c' || (body[nameStart+1]|0x20) != 'f' {
		return i, false
	}

	nameEnd := nameStart + 2
	for nameEnd < n && (body[nameEnd] == '_' || (body[nameEnd]|0x20) >= 'a' && (body[nameEnd]|0x20) <= 'z' || body[nameEnd] >= '0' && body[nameEnd] <= '9') {
		nameEnd++
	}

	name := body[nameStart:nameEnd]

	tagEnd := parser.CFTagEnd(body[i:])
	if tagEnd < 0 {
		return n, true
	}

	after := i + tagEnd + 1
	if isClose || (tagEnd > 0 && body[i+tagEnd-1] == '/') {
		return after, true
	}

	var closeTag string
	if strings.EqualFold(name, "cfscript") {
		closeTag = "</cfscript"
	} else if skipQuery && strings.EqualFold(name, "cfquery") {
		closeTag = "</cfquery"
	}

	if closeTag != "" {
		if rel := parser.IndexFold(body[after:], closeTag); rel >= 0 {
			closePos := after + rel
			if end := parser.CFTagEnd(body[closePos:]); end >= 0 {
				return closePos + end + 1, true
			}
		}

		return n, true
	}

	return after, true
}

// unquoteSimpleLiteral returns the unquoted text and true if expr is a single
// quoted CFML string literal with no `#...#` interpolation or concatenation.
func unquoteSimpleLiteral(expr string) (string, bool) {
	s := valueText(expr)
	if len(s) < 2 {
		return "", false
	}

	q := s[0]
	if (q == '"' || q == '\'') && s[len(s)-1] != q {
		// Only comments may follow the string.
		if end := parser.CFMLStringEnd(s, 0); end > 0 && codeStart(s[end:]) == len(s)-end {
			s = s[:end]
		}
	}

	if (q != '"' && q != '\'') || s[len(s)-1] != q {
		return "", false
	}

	inner := s[1 : len(s)-1]
	// Reject string concatenation like "a" & "b" or unescaped inner quote.
	for i := 0; i < len(inner); i++ {
		if inner[i] == q {
			if i+1 < len(inner) && inner[i+1] == q {
				i++

				continue
			}

			return "", false
		}

		// "##" is a literal '#', a single one opens an expression.
		if inner[i] == '#' {
			if i+1 < len(inner) && inner[i+1] == '#' {
				i++

				continue
			}

			return "", false
		}
	}

	return inner, true
}

// namedOrPositionalArg extracts a named argument (`key = val`) or falls back to
// the 0-based positional argument when no named argument matches.
func namedOrPositionalArg(args []string, name string, pos int) (string, bool) {
	for _, a := range args {
		if k, v, ok := splitNamedArg(a); ok && strings.EqualFold(k, name) {
			return v, true
		}
	}

	// Only use positional index if the argument at pos is not a named arg for another param.
	if pos >= 0 && pos < len(args) {
		if _, _, named := splitNamedArg(args[pos]); !named {
			return strings.TrimSpace(args[pos]), true
		}
	}

	return "", false
}

// splitNamedArg splits `name = value` or `name: value` (outside quotes/parens).
func splitNamedArg(arg string) (key, val string, ok bool) {
	s := strings.TrimSpace(arg)
	if s == "" || !lex.IsWordStart(s[0]) {
		return "", "", false
	}

	i := 1
	for i < len(s) && lex.IsIdent(s[i]) {
		i++
	}

	j := lex.SkipSpace(s, i)
	if j >= len(s) {
		return "", "", false
	}

	if s[j] == '=' && (j+1 >= len(s) || s[j+1] != '=') {
		return s[:i], strings.TrimSpace(s[j+1:]), true
	}

	if s[j] == ':' {
		return s[:i], strings.TrimSpace(s[j+1:]), true
	}

	return "", "", false
}

// ---------------------------------------------------------------------------
// 1. INSECURE_FILE_UPLOAD
// ---------------------------------------------------------------------------

func checkInsecureFileUpload(fc *FileContext) []report.Issue {
	var out []report.Issue

	// A. <cffile action="upload|uploadAll">
	for _, tag := range tagUses(fc, "cffile") {
		action, ok := tag.Attr("action")
		if !ok {
			continue
		}

		actLower := strings.ToLower(strings.TrimSpace(action))
		if actLower != "upload" && actLower != "uploadall" {
			continue
		}

		accept, hasAccept := tag.Attr("accept")
		extensions, hasExtensions := tag.Attr("allowedextensions")

		if (!hasAccept || isWildcardAccept(accept)) && (!hasExtensions || isWildcardExtensions(extensions)) {
			out = append(out, fc.IssueAt(tag.Start,
				"Insecure file upload: <cffile action=\""+actLower+"\"> is missing a restrictive accept allowlist.",
				"cffile"))
		}

		if strict, hasStrict := tag.Attr("strict"); hasStrict && strings.EqualFold(strings.TrimSpace(strict), "false") {
			out = append(out, fc.IssueAt(tag.Start,
				"Insecure file upload: <cffile action=\""+actLower+"\" strict=\"false\"> disables MIME-type verification.",
				"strict"))
		}

		if dest, hasDest := tag.Attr("destination"); hasDest && parser.IndexFold(dest, "expandpath") >= 0 {
			out = append(out, fc.IssueAt(tag.Start,
				"Insecure file upload: <cffile action=\""+actLower+"\"> writes directly to an expandPath() webroot destination; upload to getTempDirectory() first.",
				"destination"))
		}
	}

	// B. Script fileUpload(...) / fileUploadAll(...)
	forEachCodeCall(fc, false, func(name string, offset int, argsText string, _ bool) {
		lower := strings.ToLower(name)
		if lower != "fileupload" && lower != "fileuploadall" {
			return
		}

		args := splitArgs(argsText)
		if dest, ok := namedOrPositionalArg(args, "destination", 0); ok && parser.IndexFold(dest, "expandpath") >= 0 {
			out = append(out, fc.IssueAt(offset,
				fmt.Sprintf("Insecure file upload: %s() writes directly to an expandPath() destination; upload to getTempDirectory() first.", name),
				name))
		}

		acceptPos := 2
		strictPos := 4

		if lower == "fileuploadall" {
			acceptPos = 1
			strictPos = 3
		}

		accept, hasAccept := namedOrPositionalArg(args, "accept", acceptPos)
		if allowsSomeExtensions(args) {
			hasAccept, accept = true, ""
		}

		if !hasAccept {
			out = append(out, fc.IssueAt(offset,
				fmt.Sprintf("Insecure file upload: %s() is missing a restrictive accept allowlist.", name),
				name))
		} else if lit, ok := unquoteSimpleLiteral(accept); ok && isWildcardAccept(lit) {
			out = append(out, fc.IssueAt(offset,
				fmt.Sprintf("Insecure file upload: %s() uses wildcard accept %q.", name, lit),
				name))
		}

		if strict, ok := namedOrPositionalArg(args, "strict", strictPos); ok && strings.EqualFold(strings.TrimSpace(strict), "false") {
			out = append(out, fc.IssueAt(offset,
				fmt.Sprintf("Insecure file upload: %s() sets strict=false, disabling MIME-type verification.", name),
				name))
		}
	})

	return out
}

// allowsSomeExtensions reports whether an upload call names an
// allowedExtensions list, the allowlist Lucee and later Adobe CF take.
func allowsSomeExtensions(args []string) bool {
	for _, a := range args {
		k, v, ok := splitNamedArg(a)
		if !ok || !strings.EqualFold(k, "allowedExtensions") {
			continue
		}

		lit, isLit := unquoteSimpleLiteral(v)

		return !isLit || !isWildcardExtensions(lit)
	}

	return false
}

func isWildcardExtensions(list string) bool {
	switch strings.TrimSpace(list) {
	case "", "*", ".*", "*.*", "*/*":
		return true
	}

	return false
}

func isWildcardAccept(accept string) bool {
	trimmed := strings.TrimSpace(accept)

	return trimmed == "" || trimmed == "*" || trimmed == "*/*"
}

// ---------------------------------------------------------------------------
// 2. UNSAFE_DYNAMIC_EVAL
// ---------------------------------------------------------------------------

func checkUnsafeDynamicEval(fc *FileContext) []report.Issue {
	var out []report.Issue

	// A. evaluate(), iif(), de(), precisionEvaluate()
	forEachCodeCall(fc, false, func(name string, offset int, argsText string, _ bool) {
		lower := strings.ToLower(name)
		switch lower {
		case "evaluate", "iif", "de", "precisionevaluate":
		default:
			return
		}

		// What a string interpolates is evaluated too.
		expr := argsText
		if hashed := extractHashExprs(argsText); len(hashed) > 0 {
			expr += " " + strings.Join(hashed, " ")
		}

		if ref := findTaintedCode(fc, offset, expr, taintGeneric); ref != "" {
			msg := fmt.Sprintf("Remote code execution risk: %s() evaluates untrusted input %s.", name, ref)
			out = append(out, fc.IssueAt(offset, msg, name))

			return
		}

		// Even without a direct url/form ref, evaluate()/precisionEvaluate() on
		// a non-literal expression is a classic dynamic evaluation sink.
		if lower == "evaluate" || lower == "precisionevaluate" {
			if _, isLit := unquoteSimpleLiteral(argsText); !isLit && strings.TrimSpace(argsText) != "" {
				msg := fmt.Sprintf("Avoid dynamic code evaluation with %s(); use bracket notation or explicit logic instead.", name)
				out = append(out, fc.IssueAt(offset, msg, name))
			}
		}
	})

	// B. <cfinclude template="..."> and <cfmodule> with untrusted input
	for _, tag := range tagUses(fc, "cfinclude", "cfmodule") {
		if tmpl, ok := tag.Attr("template"); ok {
			if ref := findTaintedAttr(fc, tag.Start, tmpl, taintGeneric); ref != "" {
				msg := fmt.Sprintf("Remote/local file inclusion risk: <%s template> references untrusted input %s.", tag.Name, ref)
				out = append(out, fc.IssueAt(tag.Start, msg, ref))
			}
		}
	}

	// C. CFScript `include <expr>;` with untrusted input
	for _, reg := range fc.Regions() {
		if reg.Kind != parser.RegionScript {
			continue
		}

		out = append(out, scanScriptIncludes(fc, reg.Text, reg.Offset)...)
	}

	return out
}

func scanScriptIncludes(fc *FileContext, code string, baseOffset int) []report.Issue {
	var out []report.Issue

	sc := parser.NewScriptScanner(code)
	prev := parser.Token{Kind: parser.TokEOF}

	for {
		tok := nextCode(sc)
		if tok.Kind == parser.TokEOF {
			return out
		}

		if tok.Kind == parser.TokIdent && prev.Kind != parser.TokDot &&
			(prev.Kind != parser.TokIdent || !strings.EqualFold(prev.Value, "var")) &&
			strings.EqualFold(tok.Value, "include") {
			next := peekCode(sc)
			switch next.Kind {
			case parser.TokLParen, parser.TokEquals, parser.TokColon, parser.TokDot, parser.TokComma, parser.TokRParen, parser.TokRBrace, parser.TokEOF:
				prev = tok

				continue
			default:
			}

			exprStart := tok.Offset + len(tok.Value)
			exprEnd := exprStart

			for exprEnd < len(code) && code[exprEnd] != ';' && code[exprEnd] != '\n' {
				exprEnd++
			}

			if ref := findTaintedRef(fc, baseOffset+tok.Offset, code[exprStart:exprEnd], taintGeneric); ref != "" {
				msg := fmt.Sprintf("Remote/local file inclusion risk: include statement references untrusted input %s.", ref)
				out = append(out, fc.IssueAt(baseOffset+tok.Offset, msg, ref))
			}
		}

		prev = tok
	}
}

// ---------------------------------------------------------------------------
// 3. SSRF_CFHTTP
// ---------------------------------------------------------------------------

func checkSSRFCHttp(fc *FileContext) []report.Issue {
	return scanSSRFCHttp(fc, false)
}

func checkSSRFCHttpArg(fc *FileContext) []report.Issue {
	return scanSSRFCHttp(fc, true)
}

func scanSSRFCHttp(fc *FileContext, publicArgFallback bool) []report.Issue {
	reachable := isRequestReachableComponent(fc)

	var out []report.Issue

	inspectURL := func(offset int, urlVal string, isTagAttr bool, sinkLabel string) {
		if urlPrefixLocksHost(urlVal, isTagAttr) {
			return
		}

		// For tag attributes, inspect only the `#...#` expressions so literal
		// URL path text is not mistaken for an identifier.
		exprForTaint := urlVal
		if isTagAttr {
			hashExprs := extractHashExprs(urlVal)
			if len(hashExprs) == 0 {
				return
			}

			exprForTaint = strings.Join(hashExprs, " ")
		} else if hashExprs := extractHashExprs(urlVal); len(hashExprs) > 0 {
			// Script arguments hide `"#x#"` interpolations inside string
			// literals, which identifier extraction skips; add them back.
			exprForTaint = urlVal + " " + strings.Join(hashExprs, " ")
		}

		if !publicArgFallback {
			if ref := findTaintedRef(fc, offset, exprForTaint, taintGeneric); ref != "" {
				msg := fmt.Sprintf("Potential SSRF: %s references untrusted input %s. Validate against an allowlist of hosts/schemes.", sinkLabel, ref)
				out = append(out, fc.IssueAt(offset, msg, ref))

				return
			}
		}

		argRef, access := findArgTaintedRef(fc, offset, exprForTaint)
		if argRef == "" {
			return
		}

		switch {
		case !publicArgFallback && (access == "remote" || (access == "public" && reachable)):
			msg := fmt.Sprintf("Potential SSRF: %s scheme/host is controlled by request-reachable argument %s. Validate against an allowlist of hosts/schemes.", sinkLabel, argRef)
			out = append(out, fc.IssueAt(offset, msg, argRef))
		case publicArgFallback && access == "public" && !reachable:
			msg := fmt.Sprintf("Review potential SSRF: %s scheme/host is controlled by public function argument %s; confirm callers cannot pass untrusted input.", sinkLabel, argRef)
			out = append(out, fc.IssueAt(offset, msg, argRef))
		}
	}

	for _, tag := range fc.Tags() {
		if tag.Close || tag.Name != "cfhttp" {
			continue
		}

		if urlVal, ok := tag.Attr("url"); ok {
			inspectURL(tag.Start, urlVal, true, "<cfhttp url>")
		}
	}

	for _, tag := range fc.scriptTagUses() {
		if tag.Name != "cfhttp" || tag.call {
			continue
		}

		if urlVal, ok := tag.Attr("url"); ok {
			inspectURL(tag.Start, urlVal, true, "http url")
		}
	}

	forEachCodeCall(fc, false, func(name string, offset int, argsText string, _ bool) {
		if !strings.EqualFold(name, "cfhttp") {
			return
		}

		args := splitArgs(argsText)
		if urlVal, ok := namedOrPositionalArg(args, "url", 0); ok {
			inspectURL(offset, urlVal, false, "cfhttp() url")
		}
	})

	return out
}

// urlPrefixLocksHost reports whether urlVal starts with a fixed literal
// `http://<host>/` or `https://<host>/` prefix before any interpolation or
// concatenation, meaning dynamic values only affect the path/query and cannot
// hijack the scheme or host.
func urlPrefixLocksHost(urlVal string, isTagAttr bool) bool {
	var prefix string

	if isTagAttr {
		prefix = leadingUninterpolatedText(urlVal)
	} else {
		s := strings.TrimSpace(urlVal)
		if len(s) < 2 || (s[0] != '"' && s[0] != '\'') {
			return false
		}

		q := s[0]
		end := 1

		for end < len(s) && s[end] != q {
			end++
		}

		prefix = leadingUninterpolatedText(s[1:end])
	}

	low := strings.ToLower(strings.TrimSpace(prefix))
	rest, ok := strings.CutPrefix(low, "https://")

	if !ok {
		rest, ok = strings.CutPrefix(low, "http://")
	}

	if !ok {
		return false
	}

	slash := strings.IndexByte(rest, '/')

	return slash > 0
}

func leadingUninterpolatedText(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] == '#' {
			if i+1 < len(s) && s[i+1] == '#' {
				i++

				continue
			}

			return s[:i]
		}
	}

	return s
}

func isRequestReachableComponent(fc *FileContext) bool {
	if fc.RC == nil {
		return false
	}

	patterns := fc.RC.ParamList("SSRFChecker.requestReachableComponents")
	if len(patterns) == 0 {
		patterns = fc.RC.ParamList("SSRF_CFHTTP.requestReachableComponents")
	}

	if len(patterns) == 0 {
		return false
	}

	slashPath := strings.ToLower(filepath.ToSlash(fc.Path))
	baseName := strings.ToLower(filepath.Base(fc.Path))

	for _, pat := range patterns {
		p := strings.ToLower(strings.TrimSpace(filepath.ToSlash(pat)))
		if p == "" {
			continue
		}

		if matchPathWild(p, slashPath) || matchPathWild(p, baseName) {
			return true
		}
	}

	return false
}

// matchPathWild matches s against a wildcard pattern where '*' matches zero or
// more characters (including '/') and '?' matches any single character.
func matchPathWild(pattern, s string) bool {
	pi, si := 0, 0
	starIdx, matchIdx := -1, 0

	for si < len(s) {
		switch {
		case pi < len(pattern) && (pattern[pi] == '?' || pattern[pi] == s[si]):
			pi++
			si++
		case pi < len(pattern) && pattern[pi] == '*':
			starIdx = pi
			matchIdx = si
			pi++
		case starIdx != -1:
			pi = starIdx + 1
			matchIdx++
			si = matchIdx
		default:
			return false
		}
	}

	for pi < len(pattern) && pattern[pi] == '*' {
		pi++
	}

	return pi == len(pattern)
}

// ---------------------------------------------------------------------------
// 4. INSECURE_COOKIE
// ---------------------------------------------------------------------------

func checkInsecureCookie(fc *FileContext) []report.Issue {
	var out []report.Issue

	for _, tag := range tagUses(fc, "cfcookie") {
		// Deleting a cookie does not expose a secret value.
		if exp, ok := tag.Attr("expires"); ok {
			switch strings.ToLower(strings.ReplaceAll(exp, " ", "")) {
			case "now", "#now()#":
				continue
			}
		}

		// What attributeCollection="#attrs#" sets is not known here: only an
		// attribute written on the tag can be judged.
		_, collection := tag.Attr("attributecollection")
		if _, ok := tag.Attr("argumentcollection"); ok {
			collection = true
		}

		httpOnly, hasHTTPOnly := tag.Attr("httponly")
		if !hasHTTPOnly && !collection || strings.EqualFold(strings.TrimSpace(httpOnly), "false") || strings.TrimSpace(httpOnly) == "0" {
			out = append(out, fc.IssueAt(tag.Start,
				"Insecure cookie: <cfcookie> should set httpOnly=\"true\" to prevent client-side script access.",
				"cfcookie"))
		}

		secure, hasSecure := tag.Attr("secure")
		if !hasSecure && !collection || strings.EqualFold(strings.TrimSpace(secure), "false") || strings.TrimSpace(secure) == "0" {
			out = append(out, fc.IssueAt(tag.Start,
				"Insecure cookie: <cfcookie> should set secure=\"true\" so it is only sent over HTTPS.",
				"cfcookie"))
		}

		sameSite, hasSameSite := tag.Attr("samesite")
		if !collection && (!hasSameSite || strings.TrimSpace(sameSite) == "") {
			out = append(out, fc.IssueAt(tag.Start,
				"Insecure cookie: <cfcookie> should set sameSite (e.g. \"Lax\" or \"Strict\") to mitigate CSRF.",
				"cfcookie"))
		}
	}

	return out
}

// ---------------------------------------------------------------------------
// 5. WEAK_ENCRYPTION
// ---------------------------------------------------------------------------

var weakEncryptionAlgs = []string{"cfmx_compat", "des", "desede", "blowfish", "rc4", "arcfour"}

func checkWeakEncryption(fc *FileContext) []report.Issue {
	var out []report.Issue

	forEachCodeCall(fc, false, func(name string, offset int, argsText string, _ bool) {
		lower := strings.ToLower(name)
		algPos := 2

		switch lower {
		case "encrypt", "decrypt", "encryptbinary", "decryptbinary":
		case "generatesecretkey":
			algPos = 0
		default:
			return
		}

		args := splitArgs(argsText)

		algArg, ok := namedOrPositionalArg(args, "algorithm", algPos)
		if !ok {
			return
		}

		algLit, ok := unquoteSimpleLiteral(algArg)
		if !ok {
			return
		}

		algLower := strings.ToLower(strings.TrimSpace(algLit))
		if strings.Contains(algLower, "/ecb") {
			msg := fmt.Sprintf("Weak cipher mode %q in %s(): ECB mode leaks patterns. Prefer AES/GCM or AES/CBC with a random IV.", algLit, name)
			out = append(out, fc.IssueAt(offset, msg, algLit))

			return
		}

		baseAlg, _, _ := strings.Cut(algLower, "/")
		if slices.Contains(weakEncryptionAlgs, baseAlg) {
			msg := fmt.Sprintf("Weak encryption algorithm %q in %s(). Prefer AES/GCM or AES/CBC.", algLit, name)
			out = append(out, fc.IssueAt(offset, msg, algLit))
		}
	})

	return out
}

// ---------------------------------------------------------------------------
// 6. INSECURE_APP_SETTINGS
// ---------------------------------------------------------------------------

type appSessionCookieFlags struct {
	hasHTTPOnly bool
	hasSecure   bool
	hasSameSite bool
	dynamic     bool
}

func (f *appSessionCookieFlags) complete() bool {
	return f.dynamic || (f.hasHTTPOnly && f.hasSecure && f.hasSameSite)
}

func (f *appSessionCookieFlags) merge(other appSessionCookieFlags) {
	f.hasHTTPOnly = f.hasHTTPOnly || other.hasHTTPOnly
	f.hasSecure = f.hasSecure || other.hasSecure
	f.hasSameSite = f.hasSameSite || other.hasSameSite
	f.dynamic = f.dynamic || other.dynamic
}

func (f *appSessionCookieFlags) missing() []string {
	if f.dynamic {
		return nil
	}

	var out []string
	if !f.hasHTTPOnly {
		out = append(out, "httpOnly")
	}

	if !f.hasSecure {
		out = append(out, "secure")
	}

	if !f.hasSameSite {
		out = append(out, "sameSite")
	}

	return out
}

func checkInsecureAppSettings(fc *FileContext) []report.Issue {
	if !strings.EqualFold(filepath.Base(fc.Path), "Application.cfc") {
		return nil
	}

	pr := fc.ParseResult()
	if pr == nil {
		return nil
	}

	var (
		out               []report.Issue
		sessionMgmtOffset = -1
		cookieFlags       appSessionCookieFlags
	)

	assigns := pr.Assignments()
	for i := range assigns {
		a := &assigns[i]
		if a.Op != parser.AssignSet {
			continue
		}

		target := strings.ToLower(a.Target)
		val := valueText(a.ValueText(pr.Content))
		valLit, _ := unquoteSimpleLiteral(val)

		valNorm := strings.ToLower(valLit)
		if valNorm == "" {
			valNorm = strings.ToLower(val)
		}

		switch normalizeSessionCookieTarget(target) {
		case "this.sessionmanagement":
			switch valNorm {
			case "true", "yes", "1":
				if sessionMgmtOffset < 0 {
					sessionMgmtOffset = a.At
				}
			case "false", "no", "0":
				sessionMgmtOffset = -1
			}
		case "this.sessioncookie":
			issues, flags := checkSessionCookieStructLiteral(fc, a.At, val)
			out = append(out, issues...)

			cookieFlags.merge(flags)
		case "this.sessioncookie.httponly":
			cookieFlags.hasHTTPOnly = true

			if valNorm == "false" || valNorm == "0" {
				out = append(out, fc.IssueAt(a.At,
					"Insecure Application.cfc setting: this.sessionCookie.httpOnly should be true.",
					a.Target))
			}
		case "this.sessioncookie.secure":
			cookieFlags.hasSecure = true

			if valNorm == "false" || valNorm == "0" {
				out = append(out, fc.IssueAt(a.At,
					"Insecure Application.cfc setting: this.sessionCookie.secure should be true.",
					a.Target))
			}
		case "this.sessioncookie.samesite":
			cookieFlags.hasSameSite = true
		case "this.scriptprotect":
			if valNorm == "none" || valNorm == "false" {
				out = append(out, fc.IssueAt(a.At,
					"Insecure Application.cfc setting: this.scriptProtect is disabled (\"none\").",
					a.Target))
			}
		case "this.searchimplicitscopes":
			if valNorm == "true" || valNorm == "1" {
				out = append(out, fc.IssueAt(a.At,
					"Insecure Application.cfc setting: this.searchImplicitScopes = true enables implicit scope lookup (scope injection risk).",
					a.Target))
			}
		case "this.clientmanagement":
			if valNorm == "true" || valNorm == "1" {
				out = append(out, fc.IssueAt(a.At,
					"Insecure Application.cfc setting: this.clientManagement = true enables legacy client scope storage.",
					a.Target))
			}
		}
	}

	if sessionMgmtOffset >= 0 && !cookieFlags.complete() {
		cookieFlags.merge(inheritedSessionCookieFlags(fc, pr))

		if missing := cookieFlags.missing(); len(missing) > 0 {
			msg := fmt.Sprintf("Application.cfc enables this.sessionManagement without setting this.sessionCookie (%s); server-level settings may cover this.",
				strings.Join(missing, ", "))
			out = append(out, fc.IssueAt(sessionMgmtOffset, msg, "this.sessionCookie"))
		}
	}

	return out
}

// inheritedSessionCookieFlags walks the extends chain of Application.cfc
// (when a workspace resolver is available) to collect sessionCookie attributes
// configured in parent components.
func inheritedSessionCookieFlags(fc *FileContext, pr *parser.ParseResult) appSessionCookieFlags {
	var flags appSessionCookieFlags
	if fc.Resolver == nil || fc.Resolver.FS == nil || pr == nil || pr.Extends == "" {
		return flags
	}

	visited := map[string]bool{strings.ToLower(filepath.Clean(fc.Path)): true}
	curDir := filepath.Dir(fc.Path)
	ext := pr.Extends

	for range 5 {
		if ext == "" || flags.complete() {
			break
		}

		parentPath := fc.Resolver.ComponentPath(ext, curDir)
		if parentPath == "" {
			break
		}

		key := strings.ToLower(filepath.Clean(parentPath))
		if visited[key] {
			break
		}

		visited[key] = true

		content, err := fc.Resolver.FS.ReadFile(parentPath)
		if err != nil {
			break
		}

		parentPR := parser.Parse("", string(normalizeLineBreaks(content)), nil)
		flags.merge(collectSessionCookieFlags(parentPR))

		curDir = filepath.Dir(parentPath)
		ext = parentPR.Extends
	}

	return flags
}

func collectSessionCookieFlags(pr *parser.ParseResult) appSessionCookieFlags {
	var flags appSessionCookieFlags
	if pr == nil {
		return flags
	}

	assigns := pr.Assignments()
	for i := range assigns {
		a := &assigns[i]
		if a.Op != parser.AssignSet {
			continue
		}

		switch normalizeSessionCookieTarget(strings.ToLower(a.Target)) {
		case "this.sessioncookie":
			_, f := checkSessionCookieStructLiteral(nil, a.At, valueText(a.ValueText(pr.Content)))
			flags.merge(f)
		case "this.sessioncookie.httponly":
			flags.hasHTTPOnly = true
		case "this.sessioncookie.secure":
			flags.hasSecure = true
		case "this.sessioncookie.samesite":
			flags.hasSameSite = true
		}
	}

	return flags
}

// normalizeSessionCookieTarget maps bracket-notation keys like
// `this.sessioncookie["httponly"]` to `this.sessioncookie.httponly`.
func normalizeSessionCookieTarget(lowerTarget string) string {
	rest, ok := strings.CutPrefix(lowerTarget, "this.sessioncookie[")
	if !ok {
		return lowerTarget
	}

	inner, ok := strings.CutSuffix(strings.TrimSpace(rest), "]")
	if !ok {
		return lowerTarget
	}

	key, ok := unquoteSimpleLiteral(inner)
	if !ok {
		return lowerTarget
	}

	return "this.sessioncookie." + strings.ToLower(strings.TrimSpace(key))
}

func checkSessionCookieStructLiteral(fc *FileContext, at int, val string) ([]report.Issue, appSessionCookieFlags) {
	s := strings.TrimSpace(val)
	if len(s) < 2 || s[0] != '{' || s[len(s)-1] != '}' {
		return nil, appSessionCookieFlags{dynamic: s != ""}
	}

	var (
		out   []report.Issue
		flags appSessionCookieFlags
	)

	for _, entry := range splitArgs(s[1 : len(s)-1]) {
		k, v, ok := splitStructEntry(entry)
		if !ok {
			continue
		}

		keyLower := strings.ToLower(k)

		valLit, _ := unquoteSimpleLiteral(v)
		valNorm := strings.ToLower(valLit)

		if valNorm == "" {
			valNorm = strings.ToLower(strings.TrimSpace(v))
		}

		switch keyLower {
		case "httponly":
			flags.hasHTTPOnly = true

			if fc != nil && (valNorm == "false" || valNorm == "0") {
				out = append(out, fc.IssueAt(at,
					"Insecure Application.cfc setting: this.sessionCookie.httpOnly should be true.",
					"this.sessionCookie.httpOnly"))
			}
		case "secure":
			flags.hasSecure = true

			if fc != nil && (valNorm == "false" || valNorm == "0") {
				out = append(out, fc.IssueAt(at,
					"Insecure Application.cfc setting: this.sessionCookie.secure should be true.",
					"this.sessionCookie.secure"))
			}
		case "samesite":
			flags.hasSameSite = true
		}
	}

	return out, flags
}

// splitStructEntry splits a struct literal entry with either a bare or quoted
// key (`httpOnly: false`, `"httpOnly": false`, `'secure' = false`).
func splitStructEntry(entry string) (key, val string, ok bool) {
	s := strings.TrimSpace(entry)
	if s == "" {
		return "", "", false
	}

	if s[0] != '"' && s[0] != '\'' {
		return splitNamedArg(s)
	}

	q := s[0]
	end := 1

	for end < len(s) && s[end] != q {
		end++
	}

	if end >= len(s) {
		return "", "", false
	}

	j := lex.SkipSpace(s, end+1)
	if j >= len(s) || (s[j] != ':' && (s[j] != '=' || (j+1 < len(s) && s[j+1] == '='))) {
		return "", "", false
	}

	return s[1:end], strings.TrimSpace(s[j+1:]), true
}

// ---------------------------------------------------------------------------
// 7. UNSAFE_XML_PARSE
// ---------------------------------------------------------------------------

var unsafeJavaXMLFactories = []string{
	"javax.xml.parsers.documentbuilderfactory",
	"javax.xml.parsers.saxparserfactory",
	"javax.xml.stream.xmlinputfactory",
	"javax.xml.transform.transformerfactory",
	"javax.xml.validation.schemafactory",
	"org.xml.sax.helpers.xmlreaderfactory",
}

// externalAccessFactories are guarded by their accessExternalDTD property too.
var externalAccessFactories = []string{
	"javax.xml.transform.transformerfactory",
	"javax.xml.validation.schemafactory",
}

func checkUnsafeXMLParse(fc *FileContext) []report.Issue {
	// A guard is code: one only mentioned in a comment guards nothing.
	noDoctype := namedInCode(fc, "disallow-doctype-decl")
	noExternal := namedInCode(fc, "accessExternalDTD") || namedInCode(fc, "access_external_dtd")

	var out []report.Issue

	forEachCodeCall(fc, false, func(name string, offset int, argsText string, _ bool) {
		lower := strings.ToLower(name)
		switch lower {
		case "xmlparse", "xmlsearch":
			if ref := findTaintedRef(fc, offset, argsText, taintGeneric); ref != "" {
				msg := fmt.Sprintf("Potential XXE / XML injection: %s() receives untrusted input %s.", name, ref)
				out = append(out, fc.IssueAt(offset, msg, ref))

				return
			}

			if parser.IndexFold(argsText, "gethttprequestdata") >= 0 {
				msg := fmt.Sprintf("Potential XXE: %s() parses raw HTTP request body from getHttpRequestData().", name)
				out = append(out, fc.IssueAt(offset, msg, name))
			}
		case "createobject":
			args := splitArgs(argsText)
			if len(args) < 2 {
				return
			}

			kind, ok1 := unquoteSimpleLiteral(args[0])

			class, ok2 := unquoteSimpleLiteral(args[1])
			if !ok1 || !ok2 || !strings.EqualFold(kind, "java") {
				return
			}

			classLower := strings.ToLower(strings.TrimSpace(class))

			guarded := noDoctype || noExternal && slices.Contains(externalAccessFactories, classLower)
			if !guarded && slices.Contains(unsafeJavaXMLFactories, classLower) {
				msg := fmt.Sprintf("Potential XXE: Java XML factory %q instantiated without disabling DOCTYPE declarations (disallow-doctype-decl).", class)
				out = append(out, fc.IssueAt(offset, msg, class))
			}
		}
	})

	return out
}

// namedInCode reports whether fc names want, in any case, outside its
// comments. A "//" or "/*" opens one in script alone: in markup it is text.
func namedInCode(fc *FileContext, want string) bool {
	src := fc.BlankedText() // CFML comments are blanked here
	done := 0

	for _, r := range fc.Regions() {
		if r.Kind != parser.RegionScript || r.Offset < done {
			continue
		}

		end := min(len(src), r.Offset+len(r.Text))
		if parser.IndexFold(src[done:r.Offset], want) >= 0 || namedInScript(src[r.Offset:end], want) {
			return true
		}

		done = end
	}

	return parser.IndexFold(src[done:], want) >= 0
}

// namedInScript is namedInCode for one region of script.
func namedInScript(src, want string) bool {
	for i := 0; i < len(src); {
		next := parser.SkipOpaque(src, i)

		switch {
		case next > i && strings.HasPrefix(src[i:], "/"):
			// The "//" of a URL written bare is no comment.
			if i == 0 || src[i-1] != ':' {
				i = next

				continue
			}
		case next > i:
			if parser.IndexFold(src[i:next], want) >= 0 {
				return true
			}

			i = next

			continue
		case lex.HasPrefixFold(src[i:], want):
			return true
		}

		i++
	}

	return false
}

// ---------------------------------------------------------------------------
// 8. HARDCODED_SECRET
// ---------------------------------------------------------------------------

var secretNameHints = []string{"password", "passwd", "secret", "apikey", "api_key", "privatekey", "private_key", "accesskey", "access_key"}

var secretPlaceholders = map[string]bool{
	"password": true, "secret": true, "changeme": true, "example": true,
	"test": true, "dummy": true, "placeholder": true, "your_password": true,
	"your-password": true, "your_api_key": true, "your-api-key": true,
}

func checkHardcodedSecret(fc *FileContext) []report.Issue {
	// Skip test/spec files where fixture credentials are intentional.
	baseLower := strings.ToLower(filepath.Base(fc.Path))
	if strings.HasSuffix(baseLower, "test.cfc") || strings.HasSuffix(baseLower, "spec.cfc") {
		return nil
	}

	var out []report.Issue

	// A. <cfhttp|cfmail|cfldap|cfftp password="...">
	reported := map[int]bool{} // where the calls start whose password is

	for _, tag := range tagUses(fc, "cfhttp", "cfmail", "cfldap", "cfftp") {
		if pw, ok := tag.Attr("password"); ok && isHardcodedSecretValue(pw) {
			msg := fmt.Sprintf("Potential hardcoded credential in <%s password=\"...\">; load secrets from environment variables or a secret store.", tag.Name)
			out = append(out, fc.IssueAt(tag.Start, msg, "password"))
			reported[tag.Start] = true
		}
	}

	var spans [][2]int

	for _, c := range fc.CodeCalls() {
		if reported[c.Offset] {
			spans = append(spans, [2]int{c.ArgsStart, c.ArgsStart + len(c.ArgsText)})
		}
	}

	// B. Variable/property assignments to secret-like names with non-empty literal values.
	if pr := fc.ParseResult(); pr != nil {
		assigns := pr.Assignments()
		for i := range assigns {
			a := &assigns[i]
			if a.Op != parser.AssignSet || !looksLikeSecretName(a.Target) {
				continue
			}

			val := valueText(a.ValueText(pr.Content))

			lit, ok := unquoteSimpleLiteral(val)
			if !ok || !isHardcodedSecretValue(lit) {
				continue
			}

			out = append(out, hardcodedSecretIssue(fc, a.At, a.Target))
		}
	}

	for _, issue := range namedSecrets(fc) {
		at := issue.Locations[0].Offset
		if !slices.ContainsFunc(spans, func(s [2]int) bool { return s[0] <= at && at < s[1] }) {
			out = append(out, issue)
		}
	}

	return out
}

func hardcodedSecretIssue(fc *FileContext, offset int, name string) report.Issue {
	msg := fmt.Sprintf("Potential hardcoded secret assigned to %q; load secrets from environment variables or a secret store.", name)

	return fc.IssueAt(offset, msg, name)
}

// namedSecrets are the literal secrets given to a struct's key or a named
// argument: `{ password : "..." }`, `connect( password = "..." )`. A value of
// several words is a label or a message kept under such a key.
func namedSecrets(fc *FileContext) []report.Issue {
	var out []report.Issue

	scan := func(code string, base int) {
		toks := fc.tokens.of(code)

		for i := 1; i+3 < len(toks); i++ {
			key, sep, val := toks[i], toks[i+1], toks[i+2]

			switch toks[i-1].Kind {
			case parser.TokLBrace, parser.TokLParen, parser.TokComma, parser.TokLBracket:
			default:
				continue
			}

			switch toks[i+3].Kind {
			case parser.TokRBrace, parser.TokRParen, parser.TokComma, parser.TokRBracket:
			default:
				continue
			}

			if sep.Kind != parser.TokColon && sep.Kind != parser.TokEquals || val.Kind != parser.TokString {
				continue
			}

			name := key.Value
			if key.Kind == parser.TokString {
				name = unquoteCFMLString(name)
			} else if key.Kind != parser.TokIdent {
				continue
			}

			text := unquoteCFMLString(val.Value)
			if looksLikeSecretName(name) && isHardcodedSecretValue(text) && !strings.ContainsAny(strings.TrimSpace(text), " \t\r\n") {
				out = append(out, hardcodedSecretIssue(fc, base+key.Offset, name))
			}
		}
	}

	for _, r := range fc.Regions() {
		if r.Kind == parser.RegionScript {
			scan(r.Text, r.Offset)
		}
	}

	for _, tag := range fc.Tags("cfset", "cfreturn") {
		start := 1 + len(tag.Name)
		if text := tag.Text(); !tag.Close && len(text) > start {
			scan(text[start:], tag.Start+start)
		}
	}

	return out
}

func looksLikeSecretName(target string) bool {
	// Check the last dotted segment (e.g. `variables.apiKey` -> `apikey`).
	seg := target
	if idx := strings.LastIndexByte(seg, '.'); idx >= 0 {
		seg = seg[idx+1:]
	}

	lower := strings.ToLower(seg)
	for _, hint := range secretNameHints {
		if at := strings.LastIndex(lower, hint); at >= 0 && !describesSecret(lower[at+len(hint):]) {
			return true
		}
	}

	return false
}

// describesSecret reports whether rest, what a name has after the word for a
// secret, makes it something about one: passwordRegex, forgotPasswordFormClass.
func describesSecret(rest string) bool {
	return slices.ContainsFunc([]string{
		"regex", "regexp", "pattern", "class", "label", "field", "fieldname", "message", "hint",
		"placeholder", "length", "policy", "title", "url", "link", "page", "view", "template",
		"type", "format", "algorithm",
	}, func(word string) bool { return strings.HasSuffix(rest, word) })
}

func isHardcodedSecretValue(val string) bool {
	s := strings.TrimSpace(val)
	if len(s) < 4 || strings.Contains(s, "#") {
		return false
	}

	// What a build or a deployment fills in: @password@, ${DB_PASSWORD}.
	if s[0] == '@' && s[len(s)-1] == '@' || strings.HasPrefix(s, "${") && s[len(s)-1] == '}' {
		return false
	}

	lower := strings.ToLower(s)
	if secretPlaceholders[lower] || lower == "true" || lower == "false" {
		return false
	}

	// Ignore repeated-character masks like "****" or "xxxx".
	allSame := true

	for i := 1; i < len(lower); i++ {
		if lower[i] != lower[0] {
			allSame = false

			break
		}
	}

	return !allSame
}
