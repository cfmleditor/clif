// The names a file and a function write without declaring them.

package parser

import (
	"hash/fnv"
	"io"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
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

const filledVarsMemoKey = "parser.filledVars"

// FilledVars is the declarations of content by its tags, in markup and in
// script, for each attribute that names a variable the tag sets: <cfquery
// name="q">, `http url="a" result="local.r";`. A name with no scope is given
// the variables scope, as an assignment of one is, whether or not its function
// declares it.
func (pr *ParseResult) FilledVars(content string) []VarDef {
	if pr.Content != content {
		return nil
	}

	vars, _ := pr.Memo(filledVarsMemoKey, func() any {
		var vars []VarDef

		list := pr.readAssignments()
		for i := range list {
			a := &list[i]
			if a.Op != AssignAttribute {
				continue
			}

			name, scope, scoped := a.written()
			if name == "" {
				continue
			}

			if !scoped {
				scope = ScopeVariables
			}

			at := a.nameStart(content, name, scoped)
			if at < 0 {
				continue
			}

			def := VarDef{Name: name, Scope: scope, Line: conv.Uint32(a.Line), NameStart: at, FuncStart: -1, FuncEnd: -1}
			if fn := pr.FuncScopeAt(a.Line); fn.Start >= 0 {
				def.FuncStart, def.FuncEnd = fn.Start, fn.End
			}

			vars = append(vars, def)
		}

		return vars
	}).([]VarDef)

	return vars
}

// Writes is where the file writes the variable called name with no declaration
// that VariablesVars, FuncVars or FilledVars holds one for: `rc.total = 1`,
// `n += 1`, `param numeric n = 0;`. A name with no scope is given the variables
// scope, as FilledVars gives it.
func (pr *ParseResult) Writes(name string) []VarDef {
	var vars []VarDef

	list := pr.readAssignments()
	for i := range list {
		a := &list[i]

		written, scope, scoped := a.written()
		if a.Op == AssignAttribute || a.Local || !strings.EqualFold(written, name) {
			continue
		}

		fn := pr.FuncScopeAt(a.Line)

		switch {
		case scoped && scope == ScopeArguments, // a field of an argument, not one
			!scoped && fn.Start >= 0 && pr.FuncDeclares(fn.Start, fn.End, name): // the function's own
			continue
		case !scoped:
			scope = ScopeVariables
		}

		// Target is spelled as written but for the space around its dots.
		// For a scoped target (e.g. `variables.a = 1`, `local.c = 1`), skip past
		// the scope prefix and its dot so we never match inside the scope keyword.
		base := a.At
		if scoped {
			dot := strings.IndexByte(pr.Content[base:], '.')
			if dot < 0 {
				continue
			}

			base += dot + 1
		}

		at := strings.Index(pr.Content[base:], written)
		if at < 0 {
			continue
		}

		def := VarDef{Name: written, Scope: scope, Line: conv.Uint32(a.Line), NameStart: base + at, FuncStart: -1, FuncEnd: -1}
		if fn.Start >= 0 {
			def.FuncStart, def.FuncEnd = fn.Start, fn.End
		}

		vars = append(vars, def)
	}

	return vars
}

// nameStart is where name, the variable an attribute names, is in content, or
// -1. When scoped is true, the search starts after the scope prefix's dot.
func (a *Assignment) nameStart(content, name string, scoped bool) int {
	val := a.ValueText(content)
	offset := 0

	if scoped {
		dot := strings.IndexByte(val, '.')
		if dot < 0 {
			return -1
		}

		offset = dot + 1
	}

	at := strings.Index(val[offset:], name)
	if at < 0 {
		return -1
	}

	return a.Value[0] + offset + at
}

// written is the variable a sets and the scope it is written with, if any; no
// name where it sets none.
func (a *Assignment) written() (name string, scope Scope, scoped bool) {
	target := a.Target

	if a.Op == AssignAttribute {
		if !slices.Contains(scriptTagOutputs(a.Tag), a.Target) && (a.Target != "name" || a.Tag != "cfparam" && a.Tag != "param") {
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
	if !scoped && name != target && isScopeWord(name) {
		return "", 0, false // this[ key ] = 1 sets a field, and no variable called this
	}

	if name != target && target[len(name)] != '.' && target[len(name)] != '[' {
		return "", 0, false
	}

	return name, scope, scoped
}

// isScopeWord reports whether name, with a field after it, is a scope: one that
// ScopeForPrefix knows, or one of a custom tag's.
func isScopeWord(name string) bool {
	_, scope := ScopeForPrefix(name)

	return scope || strings.EqualFold(name, "attributes") || strings.EqualFold(name, "caller") || strings.EqualFold(name, "thistag")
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
