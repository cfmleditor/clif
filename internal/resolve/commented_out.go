package resolve

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/abspath"
	"github.com/cfmleditor/clif/internal/lex"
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
	if !abspath.Rooted(path) {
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

		if commentDeclaresFunction(text[start:end], name) {
			return true
		}

		i = max(end, i+1)
	}

	return false
}

// commentDeclaresFunction reports whether comment contains `<cffunction
// name="name">` or `function name(`.
func commentDeclaresFunction(comment, name string) bool {
	if parser.IndexFold(comment, name) < 0 {
		return false
	}

	// Tag form: `<cffunction\b[^>]*\bname\s*=\s*["']<name>["']`.
	// Scanned directly rather than via parser.CFTags, which skips CFML comments.
	for pos := 0; pos < len(comment); {
		i := parser.IndexFoldFrom(comment, "<cffunction", pos)
		if i < 0 {
			break
		}

		after := i + len("<cffunction")
		pos = after

		if after < len(comment) && lex.IsWord(comment[after]) {
			continue
		}

		gtRel := strings.IndexByte(comment[after:], '>')
		if gtRel < 0 {
			break
		}

		attrs := comment[after : after+gtRel]
		if tagAttrsMatchName(attrs, name) {
			return true
		}

		pos = after + gtRel + 1
	}

	// Script form: `\bfunction\s+<name>\s*\(`.
	for pos := 0; pos < len(comment); {
		i := parser.IndexFoldFrom(comment, "function", pos)
		if i < 0 {
			return false
		}

		pos = i + 1
		if i > 0 && lex.IsWord(comment[i-1]) {
			continue
		}

		j := i + len("function")
		if j >= len(comment) || !lex.IsRegexpSpace(comment[j]) {
			continue
		}

		j = lex.SkipRegexpSpace(comment, j)
		if !lex.HasPrefixFold(comment[j:], name) {
			continue
		}

		k := lex.SkipRegexpSpace(comment, j+len(name))
		if k < len(comment) && comment[k] == '(' {
			return true
		}
	}

	return false
}

// tagAttrsMatchName reports whether attrs contains `\bname\s*=\s*["']<want>["']`
// (case-insensitive).
func tagAttrsMatchName(attrs, want string) bool {
	for pos := 0; pos < len(attrs); {
		i := parser.IndexFoldFrom(attrs, "name", pos)
		if i < 0 {
			return false
		}

		pos = i + 1
		if i > 0 && lex.IsWord(attrs[i-1]) {
			continue
		}

		endName := i + len("name")
		if endName < len(attrs) && lex.IsWord(attrs[endName]) {
			continue
		}

		j := lex.SkipRegexpSpace(attrs, endName)
		if j >= len(attrs) || attrs[j] != '=' {
			continue
		}

		j = lex.SkipRegexpSpace(attrs, j+1)
		if j >= len(attrs) || !lex.IsQuote(attrs[j]) {
			continue
		}

		valStart := j + 1
		if !lex.HasPrefixFold(attrs[valStart:], want) {
			continue
		}

		valEnd := valStart + len(want)
		if valEnd < len(attrs) && lex.IsQuote(attrs[valEnd]) {
			return true
		}
	}

	return false
}
