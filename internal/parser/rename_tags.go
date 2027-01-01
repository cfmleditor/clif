package parser

import (
	"errors"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
)

// tagWalk reads the body of a <cffunction> for a renameWalk: each piece of
// CFML in it, a <cfset>, an attribute, a `#...#` the page evaluates, a
// <cfscript> block, as the walk reads a script function's body whole. So what
// is refused in one is refused in the other, and this adds what only tags do.
type tagWalk struct {
	*renameWalk

	// pieces are the ranges of the page that were read as code.
	pieces [][2]int
	// imported are the prefixes of the tag libraries the page imports.
	imported []string
}

// walkTagFunction reads the body of fn, a <cffunction>, with w, and returns
// where its code stands.
func walkTagFunction(content string, fn *FunctionSpan, w *renameWalk) [][2]int {
	t := &tagWalk{renameWalk: w, imported: cfimportPrefixes(content)}
	f := &varRefFinder{content: content, name: w.name, scope: ScopeLocal, outputSpans: OutputSpans(content), rename: t}

	if w.argument {
		f.scope = ScopeArguments // so that a <cfargument>'s name is one it binds
	}

	body := *fn
	body.Start, body.End = fn.Body, fn.BodyEnd

	f.walkFunction(&body)

	return t.pieces
}

// code reads text, which stands at base, as CFML.
func (t *tagWalk) code(text string, base int, expr bool) {
	t.pieces = append(t.pieces, [2]int{base, base + len(text)})
	t.walk(text, base, expr)
}

// binding reads an attribute that names a variable, `name="local.rows"`.
func (t *tagWalk) binding(tag, val string, base int) {
	head, name, dotted := strings.Cut(strings.TrimSpace(val), ".")
	if dotted && strings.EqualFold(head, "local") && strings.EqualFold(name, t.name) {
		t.declared = true
	}

	if tag == "cfargument" {
		if strings.EqualFold(strings.TrimSpace(val), t.name) {
			at := base + strings.Index(val, strings.TrimSpace(val))
			t.ranges = append(t.ranges, [2]int{at, at + len(t.name)})
		}

		return
	}

	if tag == "cfcatch" {
		trimmed := strings.TrimSpace(val)
		if trimmed != "" {
			t.take(trimmed, takenCatch)

			if t.name != "" && strings.EqualFold(trimmed, t.name) {
				t.fail("'" + t.name + "' is also what a catch binds")
			}
		}

		return
	}

	t.code(val, base, true)
}

// tag reads what the tag name, whose text is tag, does with the function's
// variables besides the expressions in it.
func (t *tagWalk) tag(name, tag string) {
	prefix, _, prefixed := strings.Cut(name, ":")

	switch {
	case name == "cfinclude":
		t.fail("the function includes a template, which reads variables by name")
	case name == "cfthread":
		t.fail("the function starts a thread, whose body has a scope of its own")
	case name == "cfmodule", strings.HasPrefix(name, "cf_"), prefixed && slices.Contains(t.imported, prefix):
		t.fail("the function calls a custom tag, which reads variables by name")
	case name == "cfargument":
		if arg := getAttr(tag, "name"); arg != "" {
			t.take(arg, takenArgument)

			if strings.EqualFold(arg, t.name) && !t.argument {
				t.fail("'" + t.name + "' is an argument, which callers pass by name")
			}
		}
	}
}

// labelAttributes hold a name that is not a variable's.
var labelAttributes = map[string]bool{
	"name": true, "dbvarname": true, "method": true, "action": true, "type": true, "class": true, "id": true,
	"column": true, "datasource": true, "hint": true, "label": true, "group": true, "displayname": true,
	"cfsqltype": true, "returntype": true, "access": true, "title": true, "component": true,
}

// attribute refuses an attribute that spells the variable's name and is
// neither known to name it nor known not to: `value="total"`.
func (t *tagWalk) attribute(tag, attr, val string) {
	if t.name == "" || labelAttributes[attr] || tag == "cfcase" ||
		!namesInPath(strings.ToLower(strings.TrimSpace(val)), strings.ToLower(t.name)) {
		return
	}

	t.fail("the function names '" + t.name + "' in a string, where no rename can follow it")
}

// query reads the SQL of a <cfquery>, whose tag is given: one of a query of
// queries reads its variables by name.
func (t *tagWalk) query(tag, sql string, base int) {
	if t.name == "" || t.mentionOnly || lex.IndexFold(sql, t.name) < 0 {
		return
	}

	isQoQ := QueriesQueries(tag) || lex.IndexFold(tag, "attributecollection") >= 0
	if isQoQ {
		scope := "local"
		if t.argument {
			scope = "arguments"
		}

		if hasQualifiedSQL(sql, scope, t.name, 0) {
			t.fail("the function runs a query of queries, whose SQL may read '" + t.name + "' in a way no rename can follow")

			return
		}
	}

	ranges, alias := tablesNamed(`"`+sql, t.name)

	switch {
	case len(ranges) == 0:
	case lex.IndexFold(tag, "attributecollection") >= 0, QueriesQueries(tag) && alias:
		t.fail("the function runs a query of queries, whose SQL may read '" + t.name + "' in a way no rename can follow")
	case QueriesQueries(tag):
		for _, r := range ranges {
			t.ranges = append(t.ranges, [2]int{base + r[0] - 1, base + r[1] - 1})
		}
	}
}

// innermostTagSpan is the smallest <cffunction> whose body holds at, or nil.
func innermostTagSpan(spans []FunctionSpan, at int) *FunctionSpan {
	var best *FunctionSpan

	for i := range spans {
		s := &spans[i]
		if s.Kind != FunctionTag || s.Body < 0 || at < s.Body || at > s.BodyEnd {
			continue
		}

		if best == nil || s.End-s.Start < best.End-best.Start {
			best = s
		}
	}

	return best
}

// planTagFunction is PlanLocalRename in owner, a <cffunction>.
func planTagFunction(content string, spans []FunctionSpan, owner *FunctionSpan, at int) (*LocalRename, error) {
	name := wordAt(content, at)
	if name == "" {
		return nil, NotAVariable("there is no name under the cursor")
	}

	w := &renameWalk{name: name, taken: map[string]string{}, nested: nestedRanges(spans, owner.Body, owner.BodyEnd)}

	pieces := walkTagFunction(content, owner, w)

	if plan, handled, err := planInPiece(content, spans, owner, pieces, at); handled {
		return plan, err
	}

	// The walk stops at what it refuses, which may come before the declaration.
	declared := w.declared || slices.ContainsFunc(pieces, func(p [2]int) bool {
		toks := scriptTokens(content[p[0]:p[1]])

		return bodyDeclaresVar(toks, 0, len(toks), name)
	})

	switch {
	case w.err != nil && (declared || w.taken[strings.ToLower(name)] == takenArgument && IsArgumentCursor(content, spans, owner, at, name)):
		return nil, w.err
	case !declared:
		return nil, NotAVariable("'" + name + "' is not declared in this function with var or local")
	case w.called && !w.assignedFn:
		return nil, refuse("'" + name + "' is also called, and a call to an unscoped name may be a method of the component, which a rename would leave behind")
	}

	slices.SortFunc(w.ranges, func(a, b [2]int) int { return a[0] - b[0] })

	return &LocalRename{Name: name, Ranges: slices.Compact(w.ranges), Taken: w.taken, StatementStart: w.statementStart}, nil
}

// planInPiece plans the rename of a variable that a callback or a catch in one
// of pieces, the code of owner, has for itself.
func planInPiece(content string, spans []FunctionSpan, owner *FunctionSpan, pieces [][2]int, at int) (plan *LocalRename, handled bool, err error) {
	i := slices.IndexFunc(pieces, func(p [2]int) bool { return at >= p[0] && at <= p[1] })
	if i < 0 {
		return nil, false, nil
	}

	piece := FunctionSpan{Kind: FunctionTag, Start: owner.Start, End: owner.End, Params: -1, ParamsEnd: -1, Body: pieces[i][0], BodyEnd: pieces[i][1]}
	scopes := append(closuresAround(content, &piece, at), renameScope{body: piece.Body, bodyEnd: piece.BodyEnd, paramsAt: -1, paramsEnd: -1})

	for _, sc := range scopes {
		var outerDeclares func(cb catchBinding, name string) bool
		if sc.body == piece.Body && sc.bodyEnd == piece.BodyEnd {
			outerDeclares = func(cb catchBinding, name string) bool {
				return tagFunctionDeclaresOutsideCatch(content, owner, pieces, cb, name)
			}
		}

		if plan, handled, err := planCatchScope(content, spans, owner, sc, at, outerDeclares); handled {
			return plan, true, err
		}

		if sc.body == piece.Body && sc.bodyEnd == piece.BodyEnd {
			break // the function's own
		}

		plan, err := planScope(content, spans, sc, at)
		if errors.Is(err, errUndeclared) {
			continue
		}

		if err == nil {
			for name, why := range mentionedNames(content, spans, owner) {
				takeName(plan.Taken, name, why)
			}
		}

		return plan, true, err
	}

	return nil, false, nil
}

// tagFunctionDeclaresOutsideCatch reports whether owner (a <cffunction>)
// declares name as an argument, local variable, or tag-bound local outside cb.
func tagFunctionDeclaresOutsideCatch(content string, owner *FunctionSpan, pieces [][2]int, cb catchBinding, name string) bool {
	if TakesArgument(content, owner, name) {
		return true
	}

	for _, p := range pieces {
		if p[0] >= cb.nameStart && p[1] <= cb.bodyEnd {
			continue
		}

		if scopeDeclaresOutsideCatch(content[p[0]:p[1]], p[0], cb, name) {
			return true
		}
	}

	if owner.Body < 0 {
		return false
	}

	localTarget := "local." + strings.ToLower(name)

	for _, tag := range CFTags(content[owner.Body:owner.BodyEnd]) {
		if tag.Close {
			continue
		}

		tagStart := owner.Body + tag.Start
		tagEnd := owner.Body + tag.End

		if tagStart >= cb.nameStart && tagEnd <= cb.bodyEnd {
			continue
		}

		for _, attr := range []string{"name", "result", "variable", "item", "index", "returnvariable"} {
			if val, ok := tag.Attr(attr); ok && strings.EqualFold(strings.TrimSpace(val), localTarget) {
				return true
			}
		}
	}

	return false
}
