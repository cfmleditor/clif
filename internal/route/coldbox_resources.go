package route

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

// routerVars are the names a router's source gives one literal value, read the
// first time an argument is a name: `var except = "new,edit"`, passed on to
// every resources() call after it.
type routerVars struct {
	content string
	literal map[string]string
}

// value is what an argument written as expr holds: a literal, or a name the
// file gives one. ok is false for anything else.
func (v *routerVars) value(expr string) (value string, ok bool) {
	if expr == "" {
		return "", false
	}

	if expr[0] == '"' || expr[0] == '\'' {
		return extractLeadingQuoted(expr), true
	}

	if v.literal == nil {
		v.literal = literalAssignments(v.content)
	}

	value, ok = v.literal[strings.ToLower(expr)]

	return value, ok
}

// pattern is a URL pattern with each `#name#` in it replaced by the name's
// value, where the file gives it one.
func (v *routerVars) pattern(p string) string {
	if strings.Count(p, "#") < 2 {
		return normalizeURLPattern(p)
	}

	parts := strings.Split(p, "#")
	for i := 1; i+1 < len(parts); i += 2 {
		if value, ok := v.value(parts[i]); ok && parts[i][0] != '"' && parts[i][0] != '\'' {
			parts[i] = value
		} else {
			parts[i] = "#" + parts[i] + "#"
		}
	}

	return normalizeURLPattern(strings.Join(parts, ""))
}

// literalAssignments are the variables content assigns a string, and only that
// string, in a statement of its own. A named argument, `except = except`, is
// not an assignment.
func literalAssignments(content string) map[string]string {
	out := map[string]string{}
	unknown := map[string]bool{}

	for i := 0; i < len(content); {
		if next := parser.SkipOpaque(content, i); next > i {
			i = next

			continue
		}

		if content[i] != '=' {
			i++

			continue
		}

		name := assignedName(content, i)
		i++

		if name == "" || i < len(content) && content[i] == '=' {
			continue
		}

		value, literal := "", false

		if at := lex.SkipSpace(content, i); at < len(content) && (content[at] == '"' || content[at] == '\'') {
			end := parser.SkipOpaque(content, at)
			after := lex.SkipSpace(content, end)
			value = extractLeadingQuoted(content[at:end])
			literal = after == len(content) || content[after] == ';' || content[after] == '}' ||
				lex.IsIdent(content[after]) && strings.Contains(content[end:after], "\n")
		}

		if had, seen := out[name]; !literal || seen && had != value {
			unknown[name] = true
		}

		out[name] = value
	}

	for name := range unknown {
		delete(out, name)
	}

	return out
}

// assignedName is the lowercase name a statement assigns with the = at eq, or
// "" where it is an argument, an attribute or part of an operator.
func assignedName(content string, eq int) string {
	word := func(end int) (string, int) {
		for end > 0 && strings.IndexByte(" \t\r\n", content[end-1]) >= 0 {
			end--
		}

		from := end
		for from > 0 && lex.IsIdent(content[from-1]) {
			from--
		}

		return strings.ToLower(content[from:end]), from
	}

	name, from := word(eq)
	if name == "" {
		return ""
	}

	before, _ := word(from)
	if before == "var" {
		return name
	}

	newLine := false

	for from > 0 && strings.IndexByte(" \t\r\n", content[from-1]) >= 0 {
		from--
		newLine = newLine || content[from] == '\n'
	}

	// A statement needs no semicolon: the line break ends the one before,
	// unless it is left open.
	if from == 0 || strings.IndexByte(";{}", content[from-1]) >= 0 ||
		newLine && (lex.IsIdent(content[from-1]) || strings.IndexByte("\"')]", content[from-1]) >= 0) {
		return name
	}

	return ""
}

// callArg is the source of a call's argument: the one named name, else the one
// at position pos, or "".
func callArg(args []string, name string, pos int) string {
	named := false

	for _, a := range args {
		if eq := strings.IndexAny(a, "=:\"'({["); eq > 0 && (a[eq] == '=' || a[eq] == ':') {
			if strings.EqualFold(strings.TrimSpace(a[:eq]), name) {
				return strings.TrimSpace(a[eq+1:])
			}

			named = true
		}
	}

	if named || pos >= len(args) {
		return ""
	}

	return args[pos]
}

// actionList is the actions an only= or except= argument names, a list or an
// array of them, or nil where it cannot be read.
func (v *routerVars) actionList(expr string) []string {
	if inner, ok := strings.CutPrefix(expr, "["); ok {
		inner, _ = strings.CutSuffix(inner, "]")

		var out []string

		for part := range strings.SplitSeq(inner, ",") {
			if name, ok := v.value(strings.TrimSpace(part)); ok {
				out = append(out, strings.ToLower(name))
			}
		}

		return out
	}

	list, ok := v.value(expr)
	if !ok || list == "" {
		return nil
	}

	out := strings.Split(strings.ToLower(list), ",")
	for i := range out {
		out[i] = strings.TrimSpace(out[i])
	}

	return out
}

// scanColdBoxResourcesCall reads resources( … ), or apiResources( … ), which
// leaves the two form actions out, as ColdBox's Router.cfc does.
func scanColdBoxResourcesCall(filePath string, vars *routerVars, args []string, callLine int, api bool) []DeclarativeRoute {
	res, _ := vars.value(callArg(args, "resource", 0))
	if res == "" {
		return nil
	}

	handler := res

	if expr := callArg(args, "handler", 1); expr != "" {
		// One the source does not spell out is not the resource's own.
		handler, _ = vars.value(expr)
	}

	id := "id"
	if p, _ := vars.value(callArg(args, "parameterName", 2)); p != "" {
		id = p
	}

	only, except := vars.actionList(callArg(args, "only", 3)), []string(nil)

	if expr := callArg(args, "except", 4); expr != "" {
		except = vars.actionList(expr)
	} else if api {
		except = []string{"new", "edit"}
	}

	base := normalizeURLPattern(res)
	if p := extractLeadingQuoted(callArg(args, "pattern", 7)); p != "" {
		base = vars.pattern(p)
	}

	one := strings.TrimSuffix(base, "/") + "/:" + id

	var out []DeclarativeRoute

	for _, r := range [...]struct{ method, pattern, action string }{
		{"GET", one + "/edit", "edit"},
		{"GET", strings.TrimSuffix(base, "/") + "/new", "new"},
		{"GET", one, "show"},
		{"PUT", one, "update"},
		{"PATCH", one, "update"},
		{"DELETE", one, "delete"},
		{"GET", base, "index"},
		{"POST", base, "create"},
	} {
		if len(only) > 0 && !slices.Contains(only, r.action) || slices.Contains(except, r.action) {
			continue
		}

		out = append(out, DeclarativeRoute{
			Framework: "coldbox", Method: r.method, Pattern: r.pattern,
			Handler: handler, Action: r.action, File: filePath, Line: callLine,
		})
	}

	return out
}
