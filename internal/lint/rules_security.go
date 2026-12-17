package lint

import (
	"fmt"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/parser"
)

func init() {
	registerSecurityRules(DefaultRegistry)
}

func registerSecurityRules(reg *Registry) {
	reg.Register(Rule{
		Code:            "XSS_UNESCAPED_OUTPUT",
		DefaultSeverity: "ERROR",
		Check:           checkXSSUnescapedOutput,
		OptIn:           true,
	})
	reg.Register(Rule{
		Code:            "OPEN_REDIRECT_CFLOCATION",
		DefaultSeverity: "WARNING",
		Check:           checkOpenRedirectCFLocation,
		OptIn:           true,
	})
	reg.Register(Rule{
		Code:            "COMMAND_INJECTION_CFEXECUTE",
		DefaultSeverity: "ERROR",
		Check:           checkCommandInjectionCFExecute,
		OptIn:           true,
	})
	reg.Register(Rule{
		Code:            "PATH_TRAVERSAL_FILE_OP",
		DefaultSeverity: "ERROR",
		Check:           checkPathTraversalFileOp,
		OptIn:           true,
	})
	reg.Register(Rule{
		Code:            "WEAK_CRYPTO_HASH",
		DefaultSeverity: "WARNING",
		Check:           checkWeakCryptoHash,
		OptIn:           true,
	})
}

// untrustedScopes are CFML request input scopes controlled by the client.
var untrustedScopes = []string{"url.", "form.", "cookie."}

// untrustedCGIFields are client-controlled CGI headers/fields.
var untrustedCGIFields = []string{"cgi.query_string", "cgi.path_info", "cgi.http_", "cgi.script_name"}

// xssSafeWrappers are CFML encoding/coercion functions that neutralize XSS.
var xssSafeWrappers = []string{
	"encodeforhtml", "encodeforhtmlattribute", "encodeforjavascript",
	"encodeforurl", "encodeforcss", "encodeforxml", "encodeforxmlattribute",
	"esapiencode", "htmleditformat", "htmlcodeformat", "xmlformat",
	"urlencodedformat", "jsstringformat", "canonicalize",
	"val", "int", "len", "isnumeric", "isvalid",
}

// pathSafeWrappers neutralize directory traversal segments.
var pathSafeWrappers = []string{"getfilefrompath", "canonicalize", "expandpath"}

// findUntrustedScopeRef returns the first untrusted scope reference (e.g.
// "url.name", "form.id", "cgi.http_referer") in expr, or "" if none.
func findUntrustedScopeRef(expr string) string {
	lower := strings.ToLower(expr)

	for _, prefix := range untrustedScopes {
		pos := 0
		for pos < len(lower) {
			idx := strings.Index(lower[pos:], prefix)
			if idx < 0 {
				break
			}

			abs := pos + idx

			pos = abs + len(prefix)
			if abs > 0 && (lex.IsIdent(expr[abs-1]) || expr[abs-1] == '.') {
				continue
			}

			end := pos
			for end < len(expr) && (lex.IsIdent(expr[end]) || expr[end] == '.') {
				end++
			}

			if end > pos {
				return expr[abs:end]
			}
		}
	}

	for _, cgiPrefix := range untrustedCGIFields {
		pos := 0
		for pos < len(lower) {
			idx := strings.Index(lower[pos:], cgiPrefix)
			if idx < 0 {
				break
			}

			abs := pos + idx

			pos = abs + len(cgiPrefix)
			if abs > 0 && (lex.IsIdent(expr[abs-1]) || expr[abs-1] == '.') {
				continue
			}

			end := pos
			for end < len(expr) && lex.IsIdent(expr[end]) {
				end++
			}

			return expr[abs:end]
		}
	}

	return ""
}

// wrapperPrefixOK reports whether a wrapper name found at expr[abs:] may count
// as the wrapper. An identifier byte before it means a longer name. A dot
// before it means a method on some object: that counts only for the real
// encoders (`application.encoder.encodeForHTML(x)`), never for the coercions
// and validators (`util.val(x)`, `obj.len(x)`), which a user method of the
// same name need not honour.
func wrapperPrefixOK(expr string, abs int, fn string) bool {
	if abs == 0 {
		return true
	}

	switch prev := expr[abs-1]; {
	case lex.IsIdent(prev):
		return false
	case prev == '.':
		return strings.HasPrefix(fn, "encodefor") || dottedEncoders[fn]
	}

	return true
}

var dottedEncoders = map[string]bool{
	"esapiencode": true, "htmleditformat": true, "htmlcodeformat": true,
	"xmlformat": true, "urlencodedformat": true, "jsstringformat": true,
	"canonicalize": true,
}

// maskSafeWrapperCalls replaces every balanced `wrapper(...)` call span in expr
// with spaces so that references inside a safe wrapper are ignored while
// unescaped sibling references (e.g. `encodeForHTML(url.a) & url.b`) remain
// visible to taint detection.
func maskSafeWrapperCalls(expr string, wrappers []string) string {
	if len(wrappers) == 0 {
		return expr
	}

	lower := strings.ToLower(expr)

	var buf []byte

	for _, fn := range wrappers {
		pos := 0
		for pos < len(lower) {
			idx := strings.Index(lower[pos:], fn)
			if idx < 0 {
				break
			}

			abs := pos + idx
			pos = abs + len(fn)

			if !wrapperPrefixOK(expr, abs, fn) || isInsideStringLiteral(expr, abs) {
				continue
			}

			lparen := lex.SkipSpace(expr, pos)
			if lparen >= len(expr) || expr[lparen] != '(' {
				continue
			}

			endIdx := findMatchingParen(expr, lparen)
			if endIdx < 0 {
				continue
			}

			if buf == nil {
				buf = []byte(expr)
			}

			for k := abs; k <= endIdx; k++ {
				buf[k] = ' '
			}

			pos = endIdx + 1
		}
	}

	if buf == nil {
		return expr
	}

	return string(buf)
}

func isInsideStringLiteral(s string, target int) bool {
	var quote byte

	for i := 0; i < target && i < len(s); i++ {
		c := s[i]
		if quote == 0 {
			if c == '"' || c == '\'' {
				quote = c
			}

			continue
		}

		if c == quote {
			if i+1 < len(s) && s[i+1] == quote {
				i++

				continue
			}

			quote = 0
		}
	}

	return quote != 0
}

func findMatchingParen(s string, lparen int) int {
	n := len(s)
	depth := 1

	for i := lparen + 1; i < n; {
		c := s[i]
		if c == '"' || c == '\'' {
			q := c

			i++
			for i < n {
				if s[i] == q {
					if i+1 < n && s[i+1] == q {
						i += 2

						continue
					}

					i++

					break
				}

				i++
			}

			continue
		}

		switch c {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}

		i++
	}

	return -1
}

func hasSafeWrapper(expr string, wrappers []string) bool {
	lower := strings.ToLower(expr)

	for _, fn := range wrappers {
		pos := 0
		for pos < len(lower) {
			idx := strings.Index(lower[pos:], fn)
			if idx < 0 {
				break
			}

			abs := pos + idx

			pos = abs + len(fn)
			if !wrapperPrefixOK(expr, abs, fn) || isInsideStringLiteral(expr, abs) {
				continue
			}

			j := lex.SkipSpace(expr, pos)
			if j < len(expr) && expr[j] == '(' {
				return true
			}
		}
	}

	return false
}

// ---------------------------------------------------------------------------
// 1. XSS_UNESCAPED_OUTPUT
// ---------------------------------------------------------------------------

func checkXSSUnescapedOutput(fc *FileContext) []report.Issue {
	src := fc.Text()

	var out []report.Issue

	// A. Tag-based <cfoutput>...</cfoutput> blocks: check #...# interpolations.
	depth := 0
	blockStart := -1

	for _, tag := range fc.Tags() {
		if tag.Name != "cfoutput" {
			continue
		}

		if !tag.Close {
			if depth == 0 {
				blockStart = tag.End
			}

			depth++
		} else if depth > 0 {
			depth--
			if depth == 0 && blockStart >= 0 && tag.Start > blockStart {
				out = append(out, scanHashXSS(fc, src[blockStart:tag.Start], blockStart)...)
				blockStart = -1
			}
		}
	}

	// B. Script writeOutput(...) calls.
	if parser.IndexFold(src, "writeoutput") >= 0 {
		for _, reg := range parser.ClassifyRegions(src) {
			if reg.Kind != parser.RegionScript {
				continue
			}

			base := regionByteOffset(src, reg)
			out = append(out, scanScriptCallUntrusted(fc, reg.Text, base, "writeoutput", xssSafeWrappers, func(ref string) string {
				return fmt.Sprintf("Potential XSS: unescaped %s passed to writeOutput(). Wrap with encodeForHTML() or an appropriate ESAPI encoder.", ref)
			})...)
		}
	}

	return out
}

func scanHashXSS(fc *FileContext, body string, baseOffset int) []report.Issue {
	var out []report.Issue

	n := len(body)
	commentDepth := 0

	for i := 0; i < n; {
		if strings.HasPrefix(body[i:], "<!---") {
			commentDepth++
			i += 5

			continue
		}

		if commentDepth > 0 {
			if strings.HasPrefix(body[i:], "--->") {
				commentDepth--
				i += 4

				continue
			}

			i++

			continue
		}

		if body[i] == '#' {
			if i+1 < n && body[i+1] == '#' {
				i += 2

				continue
			}

			j := i + 1
			for j < n && body[j] != '#' && body[j] != '\n' {
				j++
			}

			if j < n && body[j] == '#' {
				expr := body[i+1 : j]

				masked := maskSafeWrapperCalls(expr, xssSafeWrappers)
				if ref := findTaintedRef(fc, baseOffset+i, masked, taintXSS); ref != "" {
					msg := fmt.Sprintf("Potential XSS: unescaped %s inside <cfoutput>. Wrap with encodeForHTML() or an appropriate ESAPI encoder.", ref)
					out = append(out, fc.IssueAt(baseOffset+i, msg, ref))
				}

				i = j + 1

				continue
			}
		}

		i++
	}

	return out
}

// ---------------------------------------------------------------------------
// 2. OPEN_REDIRECT_CFLOCATION
// ---------------------------------------------------------------------------

func checkOpenRedirectCFLocation(fc *FileContext) []report.Issue {
	src := fc.Text()

	var out []report.Issue

	// A. <cflocation url="...">
	for _, tag := range fc.Tags() {
		if tag.Close || tag.Name != "cflocation" {
			continue
		}

		if val, ok := tag.Attr("url"); ok {
			if ref := findTaintedRef(fc, tag.Start, val, taintGeneric); ref != "" {
				msg := fmt.Sprintf("Potential open redirect: <cflocation> url references untrusted input %s. Validate against an allowlist of destinations.", ref)
				out = append(out, fc.IssueAt(tag.Start, msg, ref))
			}
		}
	}

	// B. Script location(...)
	if parser.IndexFold(src, "location") >= 0 {
		for _, reg := range parser.ClassifyRegions(src) {
			if reg.Kind != parser.RegionScript {
				continue
			}

			base := regionByteOffset(src, reg)
			out = append(out, scanScriptCallUntrusted(fc, reg.Text, base, "location", nil, func(ref string) string {
				return fmt.Sprintf("Potential open redirect: location() references untrusted input %s. Validate against an allowlist of destinations.", ref)
			})...)
		}
	}

	return out
}

// ---------------------------------------------------------------------------
// 3. COMMAND_INJECTION_CFEXECUTE
// ---------------------------------------------------------------------------

func checkCommandInjectionCFExecute(fc *FileContext) []report.Issue {
	var out []report.Issue

	for _, tag := range fc.Tags() {
		if tag.Close || tag.Name != "cfexecute" {
			continue
		}

		for _, attr := range []string{"name", "arguments"} {
			if val, ok := tag.Attr(attr); ok {
				if ref := findTaintedRef(fc, tag.Start, val, taintGeneric); ref != "" {
					msg := fmt.Sprintf("Potential command injection: <cfexecute %s> references untrusted input %s.", attr, ref)
					out = append(out, fc.IssueAt(tag.Start, msg, ref))

					break
				}
			}
		}
	}

	return out
}

// ---------------------------------------------------------------------------
// 4. PATH_TRAVERSAL_FILE_OP
// ---------------------------------------------------------------------------

var fileOpFuncs = []string{"fileread", "filereadbinary", "filewrite", "filedelete", "filecopy", "filemove", "fileappend"}

func checkPathTraversalFileOp(fc *FileContext) []report.Issue {
	src := fc.Text()

	var out []report.Issue

	// A. <cffile> and <cfinclude> tags
	for _, tag := range fc.Tags() {
		if tag.Close {
			continue
		}

		var attrs []string

		switch tag.Name {
		case "cffile":
			attrs = []string{"file", "source", "destination"}
		case "cfinclude":
			attrs = []string{"template"}
		default:
			continue
		}

		for _, attr := range attrs {
			if val, ok := tag.Attr(attr); ok {
				if ref := findTaintedRef(fc, tag.Start, val, taintPath); ref != "" && !hasSafeWrapper(val, pathSafeWrappers) {
					msg := fmt.Sprintf("Potential path traversal: <%s %s> references untrusted input %s. Sanitize with getFileFromPath() or validate against an allowlist.", tag.Name, attr, ref)
					out = append(out, fc.IssueAt(tag.Start, msg, ref))

					break
				}
			}
		}
	}

	// B. Script fileRead/fileWrite/fileDelete/fileCopy/fileMove/fileAppend calls
	for _, reg := range parser.ClassifyRegions(src) {
		if reg.Kind != parser.RegionScript {
			continue
		}

		base := regionByteOffset(src, reg)
		for _, fn := range fileOpFuncs {
			if parser.IndexFold(reg.Text, fn) < 0 {
				continue
			}

			fnName := fn
			out = append(out, scanScriptCallUntrusted(fc, reg.Text, base, fnName, pathSafeWrappers, func(ref string) string {
				return fmt.Sprintf("Potential path traversal: %s() references untrusted input %s. Sanitize with getFileFromPath() or validate against an allowlist.", fnName, ref)
			})...)
		}
	}

	return out
}

// ---------------------------------------------------------------------------
// 5. WEAK_CRYPTO_HASH
// ---------------------------------------------------------------------------

func checkWeakCryptoHash(fc *FileContext) []report.Issue {
	src := fc.Text()
	hasHash := parser.IndexFold(src, "hash") >= 0

	hasEncrypt := parser.IndexFold(src, "encrypt") >= 0
	if !hasHash && !hasEncrypt {
		return nil
	}

	var out []report.Issue

	for _, reg := range parser.ClassifyRegions(src) {
		if reg.Kind != parser.RegionScript {
			continue
		}

		base := regionByteOffset(src, reg)
		out = append(out, scanWeakCryptoInScript(fc, reg.Text, base)...)
	}

	return out
}

func scanWeakCryptoInScript(fc *FileContext, code string, baseOffset int) []report.Issue {
	var out []report.Issue

	sc := parser.NewScriptScanner(code)
	prev := parser.Token{Kind: parser.TokEOF}

	for {
		tok := nextCode(sc)
		if tok.Kind == parser.TokEOF {
			return out
		}

		if tok.Kind == parser.TokIdent && prev.Kind != parser.TokDot {
			out = appendWeakCryptoCall(fc, out, code, baseOffset, tok, sc)
		}

		prev = tok
	}
}

func appendWeakCryptoCall(fc *FileContext, out []report.Issue, code string, baseOffset int, tok parser.Token, sc *parser.Scanner) []report.Issue {
	lower := strings.ToLower(tok.Value)
	if (lower != "hash" && lower != "encrypt") || peekCode(sc).Kind != parser.TokLParen {
		return out
	}

	argsText, ok := readBalancedParenText(code, tok.Offset+len(tok.Value))
	if !ok {
		return out
	}

	switch lower {
	case "hash":
		if alg := findWeakHashAlg(argsText); alg != "" {
			msg := fmt.Sprintf("Weak cryptographic hash algorithm %q in hash(). Prefer SHA-256 or SHA-512 (or bcrypt/argon2 for passwords).", alg)
			out = append(out, fc.IssueAt(baseOffset+tok.Offset, msg, alg))
		}
	case "encrypt":
		if containsQuotedFold(argsText, "cfmx_compat") {
			msg := "Weak legacy cipher \"CFMX_COMPAT\" in encrypt(). Prefer AES/GCM or AES/CBC."
			out = append(out, fc.IssueAt(baseOffset+tok.Offset, msg, "CFMX_COMPAT"))
		}
	}

	return out
}

func findWeakHashAlg(argsText string) string {
	for _, alg := range []string{"md5", "sha", "sha-1", "sha1"} {
		if containsQuotedFold(argsText, alg) {
			return strings.ToUpper(alg)
		}
	}

	return ""
}

func containsQuotedFold(s, want string) bool {
	n := len(s)
	for i := 0; i < n; i++ {
		if s[i] == '"' || s[i] == '\'' {
			q := s[i]
			start := i + 1

			i++
			for i < n && s[i] != q {
				i++
			}

			if i < n && strings.EqualFold(strings.TrimSpace(s[start:i]), want) {
				return true
			}
		}
	}

	return false
}

// ---------------------------------------------------------------------------
// Shared script call scanner helpers
// ---------------------------------------------------------------------------

func scanScriptCallUntrusted(
	fc *FileContext,
	code string,
	baseOffset int,
	fnLower string,
	safeWrappers []string,
	msgFn func(ref string) string,
) []report.Issue {
	var out []report.Issue

	kind := taintGeneric
	if len(safeWrappers) > 0 && &safeWrappers[0] == &xssSafeWrappers[0] {
		kind = taintXSS
	} else if len(safeWrappers) > 0 && &safeWrappers[0] == &pathSafeWrappers[0] {
		kind = taintPath
	}

	sc := parser.NewScriptScanner(code)
	prev := parser.Token{Kind: parser.TokEOF}

	for {
		tok := nextCode(sc)
		if tok.Kind == parser.TokEOF {
			return out
		}

		if tok.Kind == parser.TokIdent && prev.Kind != parser.TokDot &&
			strings.EqualFold(tok.Value, fnLower) && peekCode(sc).Kind == parser.TokLParen {
			if argsText, ok := readBalancedParenText(code, tok.Offset+len(tok.Value)); ok {
				masked := maskSafeWrapperCalls(argsText, safeWrappers)
				if ref := findTaintedRef(fc, baseOffset+tok.Offset, masked, kind); ref != "" {
					out = append(out, fc.IssueAt(baseOffset+tok.Offset, msgFn(ref), ref))
				}
			}
		}

		prev = tok
	}
}

func readBalancedParenText(s string, from int) (string, bool) {
	n := len(s)

	i := lex.SkipSpace(s, from)
	if i >= n || s[i] != '(' {
		return "", false
	}

	start := i + 1
	depth := 1

	i++
	for i < n && depth > 0 {
		c := s[i]
		if c == '"' || c == '\'' {
			q := c

			i++
			for i < n {
				if s[i] == q {
					if i+1 < n && s[i+1] == q {
						i += 2

						continue
					}

					i++

					break
				}

				i++
			}

			continue
		}

		switch c {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return s[start:i], true
			}
		}

		i++
	}

	return "", false
}

func regionByteOffset(full string, reg parser.Region) int {
	if reg.StartLine == 0 {
		return 0
	}

	line := 0
	for i := range len(full) {
		if line == reg.StartLine {
			return i
		}

		if full[i] == '\n' {
			line++
		}
	}

	return 0
}
