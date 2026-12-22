package resolve

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

// LocalElsewhere is the function whose local variable call's receiver is
// named after, when that explains why nothing types it: run() declares `var
// details` and another function calls details.error(), where no such variable
// exists. It is "" when the calling function has the name itself, or the file
// writes or declares it anywhere but as a local, in which case it may be there.
func LocalElsewhere(pr *parser.ParseResult, call *parser.CallSite) string {
	name := call.Variable
	if name == "" || call.This || strings.ContainsAny(name, ".[(") || isScopeName(name) || !mentionsLocal(pr.Content, name) {
		return ""
	}

	line := int(call.Line)

	at := pr.FuncScopeAt(line)
	if at.Start >= 0 && (pr.FuncDeclares(at.Start, at.End, name) || takesArgument(pr, at, name)) {
		return ""
	}

	owner := ""

	for _, v := range pr.AllVars() {
		if !strings.EqualFold(v.Name, name) {
			continue
		}

		// A parameter is its function's as a local is, and says nothing of
		// the variable missing here.
		if v.Scope == parser.ScopeArguments {
			continue
		}

		if v.Scope != parser.ScopeLocal || v.FuncStart < 0 || line >= v.FuncStart && line <= v.FuncEnd {
			return ""
		}

		if owner == "" {
			owner = pr.FuncScopeAt(v.FuncStart).Name
		}
	}

	if owner == "" || declaresProperty(pr, name) || writtenOutsideItsFunction(pr, name) {
		return ""
	}

	return owner
}

// takesArgument reports whether the function at declares a parameter name.
func takesArgument(pr *parser.ParseResult, at parser.FuncScope, name string) bool {
	return slices.ContainsFunc(pr.Funcs, func(f parser.FunctionDef) bool {
		return int(f.Line) >= at.Start && int(f.Line) <= at.End &&
			slices.ContainsFunc(f.Arguments, func(a parser.Argument) bool { return strings.EqualFold(a.Name, name) })
	})
}

// mentionsLocal reports whether content writes `var name` or `local.name`: the
// cheap question before the declarations are read.
func mentionsLocal(content, name string) bool {
	return lex.IndexFold(content, "var "+name) >= 0 || lex.IndexFold(content, "local."+name) >= 0
}

func declaresProperty(pr *parser.ParseResult, name string) bool {
	return slices.ContainsFunc(pr.PropertySymbols(), func(p parser.PropertySymbol) bool { return strings.EqualFold(p.Name, name) })
}

// writtenOutsideItsFunction reports whether the file assigns name where it is
// no local, which puts it in the variables scope every function reads.
func writtenOutsideItsFunction(pr *parser.ParseResult, name string) bool {
	return slices.ContainsFunc(pr.Assignments(), func(a parser.Assignment) bool {
		target := a.Target
		if a.Op == parser.AssignAttribute {
			target = a.Literal
		}

		scope, rest, scoped := strings.Cut(target, ".")
		if scoped && (strings.EqualFold(scope, "variables") || strings.EqualFold(scope, "this")) {
			first, _, _ := strings.Cut(rest, ".")

			return strings.EqualFold(first, name)
		}

		if !strings.EqualFold(target, name) {
			return false
		}

		at := pr.FuncScopeAt(a.Line)

		return at.Start < 0 || !pr.FuncDeclares(at.Start, at.End, name)
	})
}
