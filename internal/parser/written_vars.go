// The names a file and a function write without declaring them.

package parser

import (
	"slices"
	"strings"
)

// WrittenVars is the names of the variables and this scopes that the file
// writes anywhere: VariablesVars and ThisVars, then those a function sets,
// `variables.x = 1` or `x = 1` where x is no variable of the function's, and
// those a tag fills, `<cfquery name="q">`. Each is in the order written and
// once, whatever its case.
func (pr *ParseResult) WrittenVars() (variables, this []string) {
	vars, thisNames := foldedNames{}, foldedNames{}
	vars.addAll(pr.VariablesVars())
	thisNames.addAll(pr.ThisVars())

	// Not Assignments, which for a server's parse asks the resolver, and that
	// the disk, about text this parse holds.
	list := pr.readAssignments()
	for i := range list {
		name, scope, scoped := list[i].written()

		switch {
		case scoped && scope == ScopeVariables:
			vars.add(name)
		case scoped && scope == ScopeThis:
			thisNames.add(name)
		case !scoped:
			if fn := pr.FuncScopeAt(list[i].Line); fn.Start < 0 || !pr.FuncDeclares(fn.Start, fn.End, name) {
				vars.add(name)
			}
		}
	}

	return vars.names, thisNames.names
}

// UndeclaredFuncVars is the names the function at scope writes with no scope
// and no declaration, and those a tag in it fills in the local scope, neither
// of which FuncVars holds. Only the function's own text is read.
func (pr *ParseResult) UndeclaredFuncVars(scope FuncScope) []string {
	lines := pr.lineStartsTable()

	from, to := lines.Span(scope.Start, scope.End, len(pr.Content))
	if from < 0 || to <= from {
		return nil
	}

	names := foldedNames{}

	for _, r := range pr.scriptRegions() {
		lo, hi := max(from, r.Offset), min(to, r.Offset+len(r.Text))
		if lo >= hi || r.Kind != RegionScript && r.Kind != RegionTag {
			continue
		}

		r.Text, r.Offset = r.Text[lo-r.Offset:hi-r.Offset], lo

		list := recordAssignments(pr.Content, []Region{r}, lines)
		for i := range list {
			switch name, at, scoped := list[i].written(); {
			case scoped && at != ScopeLocal || list[i].Local:
			case !pr.FuncDeclares(scope.Start, scope.End, name):
				names.add(name)
			}
		}
	}

	return names.names
}

// written is the variable a sets and the scope it is written with, if any; no
// name where it sets none.
func (a *Assignment) written() (name string, scope Scope, scoped bool) {
	target := a.Target

	if a.Op == AssignAttribute {
		tag := a.Tag
		if !strings.HasPrefix(tag, "cf") {
			tag = "cf" + tag
		}

		if !slices.Contains(collectionOutputAttributes(tag), a.Target) && (tag != "cfparam" || a.Target != "name") {
			return "", 0, false
		}

		target = strings.TrimSpace(a.Literal)
	}

	head, rest, dotted := strings.Cut(target, ".")
	if scope, scoped = ScopeForPrefix(head); scoped {
		if !dotted {
			return "", 0, false
		}

		target = rest
	}

	name = extractIdent(target)
	if name != target && target[len(name)] != '.' && target[len(name)] != '[' {
		return "", 0, false
	}

	return name, scope, scoped
}

// foldedNames collects names in the order first seen, one for every spelling.
type foldedNames struct {
	seen  map[string]bool
	names []string
}

func (n *foldedNames) add(name string) {
	low := strings.ToLower(name)
	if name == "" || n.seen[low] {
		return
	}

	if n.seen == nil {
		n.seen = map[string]bool{}
	}

	n.seen[low] = true
	n.names = append(n.names, name)
}

func (n *foldedNames) addAll(names []string) {
	for _, name := range names {
		n.add(name)
	}
}
