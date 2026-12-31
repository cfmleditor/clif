package resolve

import (
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

// LocalHints answers, for the calls of one file, whose local variable a
// receiver nothing types is named after. What it reads of the file it reads
// once: asked of the whole text for every call, a file's scan was quadratic.
type LocalHints struct {
	pr *parser.ParseResult
	// mentioned holds the names, lowercased, written after `var ` or `local.`:
	// the cheap question, asked before the declarations are read.
	mentioned map[string]struct{}
	// owners is the function declaring each name that is only ever a local.
	owners map[string]string
}

// NewLocalHints is the hints for pr's calls. It reads nothing until asked.
func NewLocalHints(pr *parser.ParseResult) *LocalHints { return &LocalHints{pr: pr} }

// Owner is the function whose local variable call's receiver is named after,
// when that explains why nothing types it: run() declares `var details` and
// another function calls details.error(), where no such variable exists. It is
// "" when the calling function has the name itself, or the file writes or
// declares it anywhere but as a local, in which case it may be there.
func (h *LocalHints) Owner(call *parser.CallSite) string {
	name := call.Variable
	if name == "" || call.OnThis() || strings.ContainsAny(name, ".[(") || isScopeName(name) {
		return ""
	}

	if h.mentioned == nil {
		h.mentioned = map[string]struct{}{}
		h.mention("var ")
		h.mention("local.")
	}

	key := strings.ToLower(name)
	if _, ok := h.mentioned[key]; !ok {
		return ""
	}

	at := h.pr.FuncScopeAt(int(call.Line))
	if at.Start >= 0 && h.pr.FuncDeclares(at.Start, at.End, name) {
		return ""
	}

	if h.owners == nil {
		h.owners = localOwners(h.pr)
	}

	owner := h.owners[key]
	if owner == "" || at.Start >= 0 && takesArgument(h.pr, at, name) {
		return ""
	}

	return owner
}

// mention adds the name after each prefix in the file.
func (h *LocalHints) mention(prefix string) {
	content := h.pr.Content

	for at := lex.IndexFold(content, prefix); at >= 0; at = lex.IndexFoldFrom(content, prefix, at) {
		at += len(prefix)

		end := at
		for end < len(content) && lex.IsIdent(content[end]) {
			end++
		}

		if end > at {
			h.mentioned[strings.ToLower(content[at:end])] = struct{}{}
		}
	}
}

// takesArgument reports whether the function at declares a parameter name.
func takesArgument(pr *parser.ParseResult, at parser.FuncScope, name string) bool {
	for i := range pr.Funcs {
		f := &pr.Funcs[i]
		if int(f.Line) < at.Start || int(f.Line) > at.End {
			continue
		}

		for j := range f.Arguments {
			if strings.EqualFold(f.Arguments[j].Name, name) {
				return true
			}
		}
	}

	return false
}

// localOwners is, for each name the file only ever declares as a function's
// local, lowercased, the first function that does. A name that is a property,
// declared in another scope, or assigned where it is no local, which puts it in
// the variables scope every function reads, is left out.
func localOwners(pr *parser.ParseResult) map[string]string {
	owners := map[string]string{}

	var elsewhere []string

	for _, v := range pr.AllVars() {
		key := strings.ToLower(v.Name)

		switch {
		case v.Scope == parser.ScopeArguments:
			// A parameter is its function's as a local is, and says nothing
			// of the variable missing elsewhere.
		case v.Scope != parser.ScopeLocal || v.FuncStart < 0:
			elsewhere = append(elsewhere, key)
		default:
			if _, ok := owners[key]; !ok {
				owners[key] = pr.FuncScopeAt(v.FuncStart).Name
			}
		}
	}

	for _, name := range elsewhere {
		delete(owners, name)
	}

	for _, p := range pr.PropertySymbols() {
		delete(owners, strings.ToLower(p.Name))
	}

	assignments := pr.Assignments()
	for i := range assignments {
		if name := writtenOutsideItsFunction(pr, &assignments[i], owners); name != "" {
			delete(owners, name)
		}
	}

	return owners
}

// writtenOutsideItsFunction is the name in owners, lowercased, that a assigns
// where it is no local, or "".
func writtenOutsideItsFunction(pr *parser.ParseResult, a *parser.Assignment, owners map[string]string) string {
	target := a.Target
	if a.Op == parser.AssignAttribute {
		target = a.Literal
	}

	target = strings.ToLower(target)

	scope, rest, scoped := strings.Cut(target, ".")
	if scoped && (scope == "variables" || scope == "this") {
		first, _, _ := strings.Cut(rest, ".")

		return first
	}

	if _, ok := owners[target]; !ok {
		return ""
	}

	if at := pr.FuncScopeAt(a.Line); at.Start >= 0 && pr.FuncDeclares(at.Start, at.End, target) {
		return ""
	}

	return target
}
