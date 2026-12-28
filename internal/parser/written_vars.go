// The names a file and a function write without declaring them.

package parser

import (
	"hash/fnv"
	"io"
	"slices"
	"strings"
)

// WrittenVars is the names of the variables and this scopes that the file
// writes anywhere: VariablesVars and ThisVars, then those a function sets,
// `variables.x = 1` or `x = 1` where x is no variable of the function's, and
// those a tag fills, `<cfquery name="q">`. Each is in the order written and
// once, whatever its case.
//
// sum changes with what they are set to, on any line: a function's type for one
// is a file-wide answer, which an edit inside the function leaves as the last
// parse of the whole file found it. A function that writes one counts its own
// variables too, since the value may be one of them.
func (pr *ParseResult) WrittenVars() (variables, this []string, sum uint64) {
	vars, thisNames := foldedNames{}, foldedNames{}
	vars.addAll(pr.VariablesVars())
	thisNames.addAll(pr.ThisVars())

	// Not Assignments, which for a server's parse asks the resolver, and that
	// the disk, about text this parse holds.
	list := pr.readAssignments()
	writers := map[int]bool{} // the functions that write one, by first line

	for i := range list {
		name, scope, scoped := list[i].written()
		fn := pr.FuncScopeAt(list[i].Line)

		switch {
		case scoped && scope == ScopeVariables:
			vars.add(name)
		case scoped && scope == ScopeThis:
			thisNames.add(name)
		case !scoped && (fn.Start < 0 || !pr.FuncDeclares(fn.Start, fn.End, name)):
			vars.add(name)
		default:
			continue
		}

		writers[fn.Start] = true
	}

	h := fnv.New64a()

	for i := range list {
		if a := &list[i]; writers[pr.FuncScopeAt(a.Line).Start] {
			_, _ = io.WriteString(h, a.Target+"\x00"+a.ValueText(pr.Content)+"\x00")
		}
	}

	return vars.names, thisNames.names, h.Sum64()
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
