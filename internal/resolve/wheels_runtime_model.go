package resolve

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
)

// A runtime model name cannot identify the application class. Inside Wheels
// itself we can still check a method declared by the common model API.
// Never use Model.onMissingMethod as evidence for a particular member.
func (r *Resolver) wheelsRuntimeModel(pr *parser.ParseResult, c *parser.CallSite, dir string) bool {
	if len(c.Chain) != 0 || !pr.URI.IsFile() || !c.HasSpan {
		return false
	}

	file := fileuri.Path(pr.URI)
	folder := filepath.Dir(file)
	kind := strings.ToLower(filepath.Base(folder))
	root := filepath.Dir(folder)

	switch kind {
	case "model", "view":
	case "wheels":
		if !strings.EqualFold(filepath.Base(file), "Seeder.cfc") {
			return false
		}

		root = folder
	default:
		return false
	}

	if !strings.EqualFold(filepath.Base(root), "wheels") || !strings.EqualFold(r.ComponentPath("wheels.Model", dir), filepath.Join(root, "Model.cfc")) {
		return false
	}

	scope, ok := enclosingScope(pr, c.Line)
	if !ok {
		return false
	}

	writes := onLines(pr.Assignments(), scope.Start, int(c.Line))
	previous := func(variable string, before int) (string, int) {
		name := strings.TrimPrefix(strings.ToLower(variable), "local.")
		if name == "" || strings.ContainsAny(name, ".[") {
			return "", 0
		}

		for i := len(writes) - 1; i >= 0; i-- {
			a := &writes[i]
			if a.At >= before || !strings.EqualFold(strings.TrimPrefix(strings.ToLower(a.Target), "local."), name) {
				continue
			}

			if !assignsName(a, pr.Content, name) || a.Value[1] > before {
				return "", 0
			}

			return a.ValueText(pr.Content), a.At
		}

		return "", 0
	}

	rhs, at := previous(c.Variable, int(c.StartByte))
	if rhs == "" {
		return false
	}

	if kind == "view" {
		if hasWrittenFunc(pr, "$getObject") || !r.wheelsFormModel(root, rhs) {
			return false
		}

		return r.ResolveFunc("wheels.Model", c.FuncName, dir) != nil
	}

	ts := allTokens(rhs)

	if kind == "wheels" {
		dot := 1
		if len(ts) > 3 && strings.EqualFold(ts[0].Value, "local") {
			dot = 3
		}

		if len(ts) < dot+4 || ts[dot].Kind != parser.TokDot || !strings.EqualFold(ts[dot+1].Value, "new") || ts[dot+2].Kind != parser.TokLParen || producerGroupEnd(ts, dot+2, parser.TokLParen, parser.TokRParen) != len(ts)-1 {
			return false
		}

		rhs, _ = previous(producerPath(ts[:dot]), at)
		ts = allTokens(rhs)
	}

	if len(ts) < 4 || ts[1].Kind != parser.TokLParen || producerGroupEnd(ts, 1, parser.TokLParen, parser.TokRParen) != len(ts)-1 || hasWrittenFunc(pr, ts[0].Value) {
		return false
	}

	factory := r.sourceMethods(filepath.Join(root, "global", "objects.cfm"))

	switch strings.ToLower(ts[0].Value) {
	case "model":
		if factory["model"].body != wheelsTokens(wheelsModelFactory) {
			return false
		}
	case "$createobjectfromroot":
		if kind != "model" || !strings.EqualFold(c.Caller, "$createInstance") || !wheelsRootFactoryMatches(factory["$createobjectfromroot"].body) || !strings.EqualFold(beanArgument(producerSplit(ts[2:len(ts)-1]), "method", -1), "$initModelObject") {
			return false
		}
	default:
		return false
	}

	return r.ResolveFunc("wheels.Model", c.FuncName, dir) != nil
}

func (r *Resolver) wheelsFormModel(root, rhs string) bool {
	helper := r.sourceMethods(filepath.Join(root, "view", "miscellaneous.cfc"))["$getobject"].body
	if !strings.Contains(helper, wheelsTokens("local.rv=variableScope[arguments.objectName];")) || !strings.Contains(helper, wheelsTokens("return local.rv;")) {
		return false
	}

	value := wheelsTokens(rhs)

	return value == wheelsTokens("$getObject(arguments.objectName)") || value == wheelsTokens(`StructKeyExists(arguments,"$boundObject") ? arguments.$boundObject : $getObject(arguments.objectName)`)
}
