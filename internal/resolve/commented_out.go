package resolve

import (
	"path/filepath"
	"regexp"
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// commentedOutNote is the suffix a "method not found" reason gets when the
// component declares the method only inside a comment, `<!--- <cffunction
// name="x"> ... --->` or `/* function x() {} */`: "; it is commented out in
// persist.cfc". A reader who greps the component for the method finds it and
// takes the report for wrong (tassweb's udfields and student persists, where
// a sonar clean-up commented out methods the services still call); the
// suffix says why the call fails. "" when comp is a union, does not resolve,
// or holds no such comment.
func (r *Resolver) commentedOutNote(comp, funcName, baseDir string) string {
	if comp == "" || funcName == "" || strings.Contains(comp, "|") {
		return ""
	}

	path := comp
	if !filepath.IsAbs(path) {
		path = r.ComponentPath(strings.TrimPrefix(comp, parser.EntityPrefix), baseDir)
	}

	if path == "" {
		return ""
	}

	text, err := r.readText(path)
	if err != nil || !declaredInComment(text, funcName) {
		return ""
	}

	return "; it is commented out in " + filepath.Base(path)
}

// declaredInComment reports whether text declares function name inside a
// CFML comment (`<!--- --->`, nesting included) or a `/* */` block comment.
func declaredInComment(text, name string) bool {
	if parser.IndexFold(text, name) < 0 {
		return false
	}

	decl := regexp.MustCompile(`(?i)(?:<cffunction\b[^>]*\bname\s*=\s*["']` + regexp.QuoteMeta(name) +
		`["']|\bfunction\s+` + regexp.QuoteMeta(name) + `\s*\()`)

	for i := 0; i < len(text); {
		start := -1
		end := -1

		switch {
		case strings.HasPrefix(text[i:], "<!---"):
			start, end = i, parser.SkipCFMLComment(text, i)
		case strings.HasPrefix(text[i:], "/*"):
			start = i
			if k := strings.Index(text[i+2:], "*/"); k >= 0 {
				end = i + 2 + k + 2
			} else {
				end = len(text)
			}
		}

		if start < 0 {
			i++

			continue
		}

		if decl.MatchString(text[start:end]) {
			return true
		}

		i = max(end, i+1)
	}

	return false
}
