package resolve

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
)

// builtStructMapElement returns the common component type of values stored into
// a struct map returned by fd — either a component field (`variables.users[k] =
// user; ... return variables.users`) or a local struct (`users[k] = new User();
// return users`). Returns "" unless at least one keyed write proves a concrete
// component and every keyed write agrees on it.
func (r *Resolver) builtStructMapElement(fd *parser.FunctionDef, depth int) string {
	if fd == nil || !fd.URI.IsFile() {
		return ""
	}

	file := fileuri.Path(fd.URI)

	info := r.sourceInfo(file)
	if info.content == "" || !strings.Contains(info.content, "[") {
		return ""
	}

	pr := r.plainParseOf(file, info.content)
	if pr == nil {
		return ""
	}

	body, _, ok := scriptFunction(allTokens(info.content), fd.Name, int(fd.Line))
	if !ok {
		return ""
	}

	retName, isField := returnedSimpleMapName(body)
	if retName == "" {
		return ""
	}

	baseDir := filepath.Dir(file)

	return r.structMapValueComponent(retName, isField, fd.Name, pr, baseDir, depth)
}

// localStructMapElement resolves the common component type stored into a struct
// variable `mapExpr` in pr (either `variables.users` across the component or a
// local struct `users` in caller).
func (r *Resolver) localStructMapElement(mapExpr, caller string, pr *parser.ParseResult, baseDir string, depth int) string {
	if pr == nil || mapExpr == "" {
		return ""
	}

	s := strings.TrimSpace(mapExpr)
	lower := strings.ToLower(s)

	isField := false
	name := lower

	switch {
	case strings.HasPrefix(lower, "variables."):
		name = lower[len("variables."):]
		isField = true
	case strings.HasPrefix(lower, "this."):
		name = lower[len("this."):]
		isField = true
	case strings.HasPrefix(lower, "local."):
		name = lower[len("local."):]
	}

	if name == "" || strings.ContainsAny(name, ".[]() ") {
		return ""
	}

	return r.structMapValueComponent(name, isField, caller, pr, baseDir, depth)
}

// structMapValueComponent types the values written into a struct map. depth is
// the element lookup's: a value read back from the map it is written to would
// otherwise be asked about for ever.
func (r *Resolver) structMapValueComponent(name string, isField bool, caller string, pr *parser.ParseResult, baseDir string, depth int) string {
	assigns := pr.Assignments()
	if len(assigns) == 0 {
		return ""
	}

	var (
		resolved     string
		resolvedPath string
	)

	for i := range assigns {
		a := &assigns[i]
		if a.Op != parser.AssignSet {
			continue
		}

		writeCaller := pr.FuncScopeAt(a.Line).Name
		if !isField && !strings.EqualFold(writeCaller, caller) {
			continue
		}

		if !matchesStructMapKeyWrite(a.Target, name, isField) {
			continue
		}

		rhs := strings.TrimSpace(a.ValueText(pr.Content))
		if rhs == "" || isRecordSentinel(rhs) {
			continue
		}

		comp := r.resolveStructMapRHS(rhs, conv.Uint32(a.Line), writeCaller, pr, baseDir, depth)
		if comp == "" || comp == "$any" || strings.HasPrefix(comp, "$") || isPrimitiveRecordType(comp) {
			return ""
		}

		p := r.ComponentPath(comp, baseDir)
		if p == "" {
			return ""
		}

		if resolved == "" {
			resolved = comp
			resolvedPath = p

			continue
		}

		if !strings.EqualFold(resolved, comp) && !strings.EqualFold(resolvedPath, p) {
			return ""
		}
	}

	if resolvedPath == "" {
		return ""
	}

	return r.withSubclasses(resolvedPath)
}

func (r *Resolver) resolveStructMapRHS(rhs string, line uint32, caller string, pr *parser.ParseResult, baseDir string, depth int) string {
	if comp := r.resolveRecordValueExpr(rhs, line, caller, pr, baseDir, lookupCtx{depth: depth + 1}); comp != "" {
		return comp
	}

	// Handle `new Comp(...)` directly.
	if strings.HasPrefix(strings.ToLower(rhs), "new ") {
		rest := strings.TrimSpace(rhs[4:])
		if idx := strings.IndexByte(rest, '('); idx > 0 {
			name := strings.Trim(strings.TrimSpace(rest[:idx]), "\"'")
			if name != "" && r.ComponentPath(name, baseDir) != "" {
				return name
			}
		}
	}

	return ""
}

func matchesStructMapKeyWrite(target, name string, isField bool) bool {
	base := collectionKeyedBase(target)
	if base == "" || !strings.EqualFold(base, name) {
		return false
	}

	lower := strings.ToLower(strings.TrimSpace(target))
	if isField {
		return strings.HasPrefix(lower, "variables.") || strings.HasPrefix(lower, "this.")
	}

	return !strings.HasPrefix(lower, "variables.") && !strings.HasPrefix(lower, "this.")
}

// returnedSimpleMapName returns the variable/field name if every top-level
// return in body returns the same simple identifier or `variables.<name>` /
// `this.<name>`.
func returnedSimpleMapName(body []parser.Token) (name string, isField bool) {
	for i := 0; i+1 < len(body); i++ {
		if body[i].Kind == parser.TokIdent && strings.EqualFold(body[i].Value, "function") {
			j := i + 1
			for j < len(body) && body[j].Kind != parser.TokLBrace {
				j++
			}

			if j < len(body) {
				if end := producerGroupEnd(body, j, parser.TokLBrace, parser.TokRBrace); end >= 0 {
					i = end

					continue
				}
			}
		}

		if body[i].Kind != parser.TokIdent || !strings.EqualFold(body[i].Value, "return") {
			continue
		}

		var (
			gotName  string
			gotField bool
			nextIdx  int
		)

		switch {
		case body[i+1].Kind == parser.TokIdent && i+3 < len(body) &&
			body[i+2].Kind == parser.TokDot && body[i+3].Kind == parser.TokIdent &&
			(strings.EqualFold(body[i+1].Value, "variables") || strings.EqualFold(body[i+1].Value, "this") || strings.EqualFold(body[i+1].Value, "local")):
			gotName = strings.ToLower(body[i+3].Value)
			gotField = !strings.EqualFold(body[i+1].Value, "local")
			nextIdx = i + 4
		case body[i+1].Kind == parser.TokIdent:
			gotName = strings.ToLower(body[i+1].Value)
			gotField = false
			nextIdx = i + 2
		default:
			return "", false
		}

		// Must be the entire return expression (followed by ';', '}', or newline).
		if nextIdx < len(body) && body[nextIdx].Kind != parser.TokSemicolon && body[nextIdx].Kind != parser.TokRBrace && body[nextIdx].Line == body[nextIdx-1].Line {
			return "", false
		}

		if name == "" {
			name = gotName
			isField = gotField
		} else if name != gotName || isField != gotField {
			return "", false
		}
	}

	return name, isField
}
