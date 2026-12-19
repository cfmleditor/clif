package resolve

import (
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

// injectedValue is the value init() gives variable (variables.x), when that is
// the only write of x in the file, and "" otherwise. It is read once a parse for
// each variable: the walk of every assignment, made at every call on the
// variable, was quadratic in a component full of them.
func injectedValue(pr *parser.ParseResult, variable string) string {
	value, _ := pr.Memo("resolve.injectedValue."+strings.ToLower(variable), func() any {
		field := variable[len("variables."):]

		var rhs string

		assignments := pr.Assignments()
		for i := range assignments {
			a := &assignments[i]
			if strings.EqualFold(a.Target, field) || lex.HasPrefixFold(a.Target, "variables[") {
				return ""
			}

			if !strings.EqualFold(a.Target, variable) {
				continue
			}

			if rhs != "" || a.Operator != "=" || !a.StartsStatement() || !strings.EqualFold(pr.FuncScopeAt(a.Line).Name, "init") {
				return ""
			}

			rhs = a.ValueText(pr.Content)
		}

		return rhs
	}).(string)

	return value
}

// An optional override has no proven type. In the normal report only,
// accept direct calls supported by the fallback constructor. This never
// types a chain or changes the editor's inferred return values.
func (r *Resolver) injectedDefault(in *classifyInput) bool {
	pr, c := in.pr, in.call
	if pr == nil || !noRefReceiver(c, in.reason) || len(c.Variable) <= 10 || !strings.EqualFold(c.Variable[:10], "variables.") {
		return false
	}

	field := c.Variable[len("variables."):]
	if !isIdent(field) || strings.EqualFold(c.Caller, "init") {
		return false
	}

	rhs := injectedValue(pr, c.Variable)
	if !strings.Contains(rhs, "?") {
		return false
	}

	t := significantTokens(rhs)
	// isObject(arguments.x) ? arguments.x : new package.Service()
	if len(t) < 15 || t[4].Kind != parser.TokIdent {
		return false
	}

	for i, w := range []string{"isObject", "(", "arguments", ".", t[4].Value, ")", "?", "arguments", ".", t[4].Value, ":", "new"} {
		if !strings.EqualFold(t[i].Value, w) {
			return false
		}
	}

	arg := argumentOf(pr, "init", t[4].Value)
	if arg == nil || arg.Required || arg.Default == nil || (*arg.Default != `""` && *arg.Default != "''") || (arg.Type != "" && !strings.EqualFold(arg.Type, "any")) {
		return false
	}

	if t[len(t)-2].Kind != parser.TokLParen || t[len(t)-1].Kind != parser.TokRParen {
		return false
	}

	name := strings.TrimSpace(rhs[t[12].Offset:t[len(t)-2].Offset])
	if !isIdent(name) && !isDottedName(name) {
		return false
	}

	path := r.ComponentPath(name, in.baseDir)

	return path != "" && r.LookupFuncWithExtends(path, c.FuncName) != nil
}
