package parser

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/abspath"
	"github.com/cfmleditor/clif/internal/lex"
)

// envName is how a variable is remembered: lowercased, without the local. or
// variables. that CFML lets a component's pseudo-constructor leave off.
func envName(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	for _, scope := range []string{"local.", "variables."} {
		name = strings.TrimPrefix(name, scope)
	}

	return name
}

// cleanMappingPath is a mapping's directory: a relative one is the
// application's, as the literal form has always been read.
func cleanMappingPath(p, appDir string) string {
	p = filepath.FromSlash(p)
	p = abspath.From(appDir, p)

	return filepath.Clean(p)
}

// evalPathExpr evaluates the path expressions an Application.cfc builds a
// mapping from: string literals joined by &, expandPath(), the file's own
// directory by getDirectoryFromPath( getCurrentTemplatePath() ) (or
// getBaseTemplatePath(), which from Application.cfc is a page beside it, as
// near as can be said without a request), a variable assigned above, and an
// earlier mapping. Anything else — a url.x, a ternary, a function of a
// server's own — is not a path the source states, and the whole expression
// is declined rather than half-read.
func evalPathExpr(expr string, env map[string]string, appDir string) (string, bool) {
	if len(expr) > 8192 || strings.Count(expr, "(") > 32 {
		return "", false
	}

	var b strings.Builder

	for _, term := range splitConcat(expr) {
		v, ok := evalPathTerm(term, env, appDir)
		if !ok {
			return "", false
		}

		b.WriteString(v)
	}

	return b.String(), b.Len() > 0
}

// sitePath is the file system path expandPath gives p. A path that starts at a
// separator is the site's, whose root is taken to be the directory of the
// application being read (base), unless it is a full path already: one under
// the same top directory as appDir.
func sitePath(p, base, appDir string) string {
	p = filepath.FromSlash(p)
	if !abspath.Rooted(p) || filepath.VolumeName(p) != "" {
		return abspath.From(appDir, p)
	}

	top := func(path string) string {
		path = strings.TrimLeft(filepath.ToSlash(path[len(filepath.VolumeName(path)):]), `/\`)
		first, _, _ := strings.Cut(path, "/")

		return first
	}

	if first := top(p); first == "" || strings.EqualFold(first, top(appDir)) {
		return abspath.From(appDir, p)
	}

	if base != "" {
		appDir = filepath.Dir(base)
	}

	return filepath.Join(appDir, p)
}

func evalPathTerm(term string, env map[string]string, appDir string) (string, bool) {
	term = strings.TrimSpace(term)

	if lit, ok := stringLiteral(term); ok {
		return lit, true
	}

	if v, ok := interpolatedPath(term, env, appDir); ok {
		return v, true
	}

	if arg, ok := callArg(term, "expandPath"); ok {
		v, ok := evalPathExpr(arg, env, appDir)
		if !ok {
			return "", false
		}

		// expandPath resolves against the template's directory and keeps a
		// trailing separator, which the next & usually relies on.
		abs := sitePath(v, env["@baseTemplate"], appDir)

		if strings.HasSuffix(v, "/") || strings.HasSuffix(v, "\\") {
			abs += string(filepath.Separator)
		}

		return abs, true
	}

	if arg, ok := callArg(term, "getDirectoryFromPath"); ok {
		v, ok := evalPathExpr(arg, env, appDir)
		if !ok {
			return "", false
		}

		return filepath.Dir(filepath.FromSlash(v)) + string(filepath.Separator), true
	}

	for _, fn := range []string{"getCurrentTemplatePath", "getBaseTemplatePath"} {
		if arg, ok := callArg(term, fn); ok && strings.TrimSpace(arg) == "" {
			if value := env["@template"]; value != "" && fn == "getCurrentTemplatePath" {
				return value, true
			}

			if value := env["@baseTemplate"]; value != "" && fn == "getBaseTemplatePath" {
				return value, true
			}

			return filepath.Join(appDir, "Application.cfc"), true
		}
	}

	if value, ok := slicedMappingPath(term, env, appDir); ok {
		return value, true
	}

	if value, ok := replacedMappingPath(term, env, appDir); ok {
		return value, true
	}

	if value, ok := editedMappingPath(term, env, appDir); ok {
		return value, true
	}

	// variables["root"]
	if scope, name, ok := strings.Cut(term, "["); ok && isDottedName(scope) && strings.HasSuffix(name, "]") {
		if name, ok := stringLiteral(strings.TrimSpace(strings.TrimSuffix(name, "]"))); ok && isDottedName(name) {
			term = scope + "." + name
		}
	}

	if key, ok := mappingTargetKey(term); ok {
		v, ok := env["mapping:"+strings.ToLower(strings.Trim(strings.TrimSpace(key), "/"))]

		return v, ok
	}

	if isDottedName(term) {
		v, ok := env[envName(term)]

		return v, ok
	}

	return "", false
}

// interpolatedPath evaluates a string with expressions in it, as older code
// writes a path: `"#expandPath( "./" )#lib"`. Every expression must be one
// evalPathExpr reads.
func interpolatedPath(term string, env map[string]string, appDir string) (string, bool) {
	if len(term) < 2 || !lex.IsQuote(term[0]) || !strings.Contains(term, "#") {
		return "", false
	}

	sc := NewScriptScanner(term)
	if sc.NextSkipComments().Kind != TokString || sc.Pos() != len(term) {
		return "", false
	}

	var b strings.Builder

	for rest := term[1 : len(term)-1]; rest != ""; {
		text, after, found := strings.Cut(rest, "#")
		b.WriteString(text)

		if !found {
			break
		}

		inner, tail, closed := strings.Cut(after, "#")
		if !closed {
			return "", false
		}

		rest = tail

		if inner == "" {
			// A doubled # is the character.
			b.WriteByte('#')

			continue
		}

		v, ok := evalPathExpr(inner, env, appDir)
		if !ok {
			return "", false
		}

		b.WriteString(v)
	}

	return b.String(), b.Len() > 0
}

// splitConcat splits an expression at the & operators outside strings and
// parentheses.
func splitConcat(expr string) []string {
	var (
		parts []string
		depth int
		quote byte
		start int
	)

	for i := range len(expr) {
		c := expr[i]

		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			depth--
		case c == '&' && depth == 0:
			parts = append(parts, expr[start:i])
			start = i + 1
		}
	}

	return append(parts, expr[start:])
}

// stringLiteral is the text of a quoted literal holding no interpolation.
func stringLiteral(term string) (string, bool) {
	if len(term) < 2 || (term[0] != '"' && term[0] != '\'') || term[len(term)-1] != term[0] {
		return "", false
	}

	body := term[1 : len(term)-1]
	if strings.ContainsRune(body, '#') || strings.IndexByte(body, term[0]) >= 0 {
		return "", false
	}

	return body, true
}

// callArg is the argument text of term when term is a call to fn, alone.
func callArg(term, fn string) (string, bool) {
	if len(term) < len(fn)+2 || !strings.EqualFold(term[:len(fn)], fn) {
		return "", false
	}

	rest := strings.TrimSpace(term[len(fn):])
	if len(rest) < 2 || rest[0] != '(' || rest[len(rest)-1] != ')' {
		return "", false
	}

	return rest[1 : len(rest)-1], true
}

func isDottedName(s string) bool {
	if s == "" {
		return false
	}

	for i := range len(s) {
		if c := s[i]; c != '.' && c != '_' && (c < '0' || c > '9') && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') {
			return false
		}
	}

	return true
}

// ParseAppBeanPaths extracts bean path declarations from Application.cfc content.
// Supports:
//   - this.beanPaths["namespace"] = expandPath("./path") or "path"
//   - variables.framework.diLocations = "path1,path2" (FW/1 convention, unnamespaced)
func ParseAppBeanPaths(content string, appDir string) map[string]string {
	out := make(map[string]string)

	for _, a := range beanPathAssignments(content) {
		ns, val := a.namespace, a.dir

		val = abspath.From(appDir, val)

		out[ns] = filepath.Clean(val)
	}

	// An FW/1 application that names no diLocations has DI/1 search
	// "model,controllers" (framework/one.cfc's default).
	locations, ok := diLocations(content)
	if !ok && isFW1(content) {
		locations = []string{"model", "controllers"}
	}

	if len(out) == 0 {
		for _, p := range locations {
			abs := filepath.Clean(sitePath(p, "", appDir))

			ns := ""
			if len(locations) > 1 {
				// Two folders may share a name: /admin/model, /shop/model.
				if ns = filepath.Base(abs); out[ns] != "" {
					ns = filepath.ToSlash(p)
				}
			}

			out[ns] = abs
		}
	}

	if len(out) == 0 {
		return nil
	}

	return out
}
