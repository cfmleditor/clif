package lint

import (
	"fmt"
	"slices"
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

// bracketRef is the first `scope["key"]` or `scope[ expr ]` in expr, lower being
// expr lowercased. fields, when given, are the only keys of scope that count,
// written with a dot.
func bracketRef(expr, lower, scope string, fields []string) string {
	for pos := 0; ; {
		idx := strings.Index(lower[pos:], scope)
		if idx < 0 {
			return ""
		}

		at := pos + idx
		pos = at + len(scope)

		open := lex.SkipSpace(expr, pos)
		if open >= len(expr) || expr[open] != '[' || at > 0 && (lex.IsIdent(expr[at-1]) || expr[at-1] == '.') {
			continue
		}

		length := strings.IndexByte(expr[open:], ']')
		if length < 0 {
			continue
		}

		key := scope + "." + strings.Trim(lower[open+1:open+length], " \t\r\n\"'")
		if fields == nil || slices.ContainsFunc(fields, func(f string) bool { return strings.HasPrefix(key, f) }) {
			// A key that is no plain word was blanked with the strings.
			if strings.TrimSpace(expr[open+1:open+length]) == "" {
				return expr[at:pos] + "[...]"
			}

			return expr[at : open+length+1]
		}
	}
}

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

		if ref := bracketRef(expr, lower, strings.TrimSuffix(prefix, "."), nil); ref != "" {
			return ref
		}
	}

	if ref := bracketRef(expr, lower, "cgi", untrustedCGIFields); ref != "" {
		return ref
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

	quoted := literalBytes(expr)

	for _, fn := range wrappers {
		pos := 0
		for pos < len(lower) {
			idx := strings.Index(lower[pos:], fn)
			if idx < 0 {
				break
			}

			abs := pos + idx
			pos = abs + len(fn)

			if !wrapperPrefixOK(expr, abs, fn) || quoted[abs] {
				continue
			}

			lparen := lex.SkipSpace(expr, pos)
			if lparen >= len(expr) || expr[lparen] != '(' {
				continue
			}

			endIdx := parser.ClosingParen(expr, lparen)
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

// literalBytes marks the bytes of s that lie inside a string literal, past its
// opening quote.
func literalBytes(s string) []bool {
	in := make([]bool, len(s))

	var quote byte

	for i := 0; i < len(s); i++ {
		c := s[i]
		in[i] = quote != 0

		switch {
		case quote == 0:
			if c == '"' || c == '\'' {
				quote = c
			}
		case c != quote:
		case i+1 < len(s) && s[i+1] == quote:
			i++
			in[i] = true
		default:
			quote = 0
		}
	}

	return in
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

	// B. writeOutput(...) and Lucee's echo(...).
	return append(out, untrustedCalls(fc, []string{"writeoutput", "echo"}, xssSafeWrappers, taintXSS, func(name, ref string) string {
		if name == "writeoutput" {
			name = "writeOutput"
		}

		return fmt.Sprintf("Potential XSS: unescaped %s passed to %s(). Wrap with encodeForHTML() or an appropriate ESAPI encoder.", ref, name)
	})...)
}

func scanHashXSS(fc *FileContext, body string, baseOffset int) []report.Issue {
	var out []report.Issue

	n := len(body)

	for i := 0; i < n; {
		if strings.HasPrefix(body[i:], "<!---") {
			i = parser.SkipCFMLComment(body, i)

			continue
		}

		if next, ok := skipCFTagInOutput(body, i, true); ok {
			i = next

			continue
		}

		if body[i] == '#' {
			if i+1 < n && body[i+1] == '#' {
				i += 2

				continue
			}

			if j := hashExprEnd(body, i+1); j >= 0 && !strings.Contains(body[i:j], "\n") {
				expr := body[i+1 : j]

				masked := maskSafeWrapperCalls(codeOfExpr(expr), xssSafeWrappers)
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
	var out []report.Issue

	// A. <cflocation url="...">
	for _, tag := range tagUses(fc, "cflocation") {
		if val, ok := tag.Attr("url"); ok {
			if ref := findTaintedAttr(fc, tag.Start, val, taintGeneric); ref != "" {
				msg := fmt.Sprintf("Potential open redirect: <cflocation> url references untrusted input %s. Validate against an allowlist of destinations.", ref)
				out = append(out, fc.IssueAt(tag.Start, msg, ref))
			}
		}
	}

	// B. location(...)
	return append(out, untrustedCalls(fc, []string{"location"}, nil, taintGeneric, func(_, ref string) string {
		return fmt.Sprintf("Potential open redirect: location() references untrusted input %s. Validate against an allowlist of destinations.", ref)
	})...)
}

// ---------------------------------------------------------------------------
// 3. COMMAND_INJECTION_CFEXECUTE
// ---------------------------------------------------------------------------

func checkCommandInjectionCFExecute(fc *FileContext) []report.Issue {
	var out []report.Issue

	for _, tag := range tagUses(fc, "cfexecute") {
		for _, attr := range []string{"name", "arguments"} {
			if val, ok := tag.Attr(attr); ok {
				if ref := findTaintedAttr(fc, tag.Start, val, taintGeneric); ref != "" {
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

var fileOpFuncs = []string{
	"fileread", "filereadbinary", "filewrite", "filedelete", "filecopy", "filemove", "fileappend",
	"fileopen", "directorylist", "directorydelete", "directorycreate",
}

// pathAttrs are the attributes that name a file or a folder.
var pathAttrs = map[string][]string{
	"cffile":      {"file", "source", "destination"},
	"cfinclude":   {"template"},
	"cfmodule":    {"template"},
	"cfcontent":   {"file"},
	"cfdirectory": {"directory", "newdirectory"},
}

func checkPathTraversalFileOp(fc *FileContext) []report.Issue {
	var out []report.Issue

	// A. The tags that take a path.
	for _, tag := range tagUses(fc, "cffile", "cfinclude", "cfmodule", "cfcontent", "cfdirectory") {
		for _, attr := range pathAttrs[tag.Name] {
			if val, ok := tag.Attr(attr); ok {
				if ref := findTaintedRef(fc, tag.Start, maskSafeWrapperCalls(codeOfText(val), pathSafeWrappers), taintPath); ref != "" {
					msg := fmt.Sprintf("Potential path traversal: <%s %s> references untrusted input %s. Sanitize with getFileFromPath() or validate against an allowlist.", tag.Name, attr, ref)
					out = append(out, fc.IssueAt(tag.Start, msg, ref))

					break
				}
			}
		}
	}

	// B. fileRead(...) and the rest.
	return append(out, untrustedCalls(fc, fileOpFuncs, pathSafeWrappers, taintPath, func(name, ref string) string {
		return fmt.Sprintf("Potential path traversal: %s() references untrusted input %s. Sanitize with getFileFromPath() or validate against an allowlist.", name, ref)
	})...)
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

	forEachCodeCall(fc, false, func(name string, offset int, argsText string, _ bool) {
		out = appendWeakCryptoCall(fc, out, name, offset, argsText)
	})

	return out
}

func appendWeakCryptoCall(fc *FileContext, out []report.Issue, name string, offset int, argsText string) []report.Issue {
	switch strings.ToLower(name) {
	case "hash":
		if alg := findWeakHashAlg(argsText); alg != "" {
			msg := fmt.Sprintf("Weak cryptographic hash algorithm %q in hash(). Prefer SHA-256 or SHA-512 (or bcrypt/argon2 for passwords).", alg)
			out = append(out, fc.IssueAt(offset, msg, alg))
		}
	case "encrypt":
		if containsQuotedFold(argsText, "cfmx_compat") {
			msg := "Weak legacy cipher \"CFMX_COMPAT\" in encrypt(). Prefer AES/GCM or AES/CBC."
			out = append(out, fc.IssueAt(offset, msg, "CFMX_COMPAT"))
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

// readBalancedParenText is the text between the parentheses opening at or after
// the spaces from s[from].
func readBalancedParenText(s string, from int) (string, bool) {
	i := lex.SkipSpace(s, from)
	if i >= len(s) || s[i] != '(' {
		return "", false
	}

	end := parser.ClosingParen(s, i)
	if end < 0 {
		return "", false
	}

	return s[i+1 : end], true
}
