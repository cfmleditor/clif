package resolve

import (
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
)

// A Wheels test can assign a finder result to a field of another model.
// Follow only a nearby assignment and a literal single-valued include.
// Require the concrete method even if the model has onMissingMethod.
func (r *Resolver) wheelsFinderField(pr *parser.ParseResult, c *parser.CallSite, dir string) string {
	if pr == nil || !pr.URI.IsFile() || len(c.Chain) != 0 || !c.HasSpan || int(c.StartByte) > len(pr.Content) || !strings.Contains(c.Variable, ".") {
		return ""
	}

	at, ok := receiverWrittenBefore(pr.Content, int(c.StartByte), c.Variable)
	if !ok {
		return ""
	}

	scope := pr.FuncScopeAt(int(c.Line))
	writes := between(pr.Assignments(), max(0, at-1024), at)
	receiver := strings.ToLower(c.Variable)

	for i := len(writes) - 1; i >= 0; i-- {
		w := &writes[i]
		if w.Line < scope.Start {
			return ""
		}

		target := strings.ToLower(w.Target)

		if receiver != target && !strings.HasPrefix(receiver, target+".") {
			continue
		}

		if !strings.Contains(target, ".") || !w.StartsStatement() || w.Op != parser.AssignSet || w.Value[1] > at {
			return ""
		}

		rhs := w.ValueText(pr.Content)
		if !mentions(rhs, "findOne") {
			return ""
		}

		association := strings.TrimPrefix(strings.TrimPrefix(receiver, target), ".")
		if !finderFieldGap(pr.Content[w.Value[1]:at], target) {
			return ""
		}

		return r.finderFieldTarget(pr, w, c, association, dir)
	}

	return ""
}

// Wheels validation can attach errors to the root and each parent in
// sequence. Only cross addError calls with two literal strings.
func finderFieldGap(gap, target string) bool {
	root, _, _ := strings.Cut(target, ".")

	for stmt := range strings.SplitSeq(gap, ";") {
		if strings.TrimSpace(stmt) == "" {
			continue
		}

		if strings.Contains(stmt, "#") {
			return false
		}

		text := wheelsTokens(stmt)

		rest, ok := strings.CutPrefix(text, wheelsTokens(target+".addError("))
		if !ok {
			rest, ok = strings.CutPrefix(text, wheelsTokens(root+".addError("))
		}

		if !ok {
			return false
		}

		ts := producerTokens(rest)
		if len(ts) != 4 || ts[0].Kind != parser.TokString || ts[1].Value != "," || ts[2].Kind != parser.TokString || ts[3].Value != ")" {
			return false
		}
	}

	return true
}

func (r *Resolver) finderFieldTarget(pr *parser.ParseResult, w *parser.Assignment, c *parser.CallSite, association, dir string) string {
	file := fileuri.Path(pr.URI)

	ts := allTokens(w.ValueText(pr.Content))
	if len(ts) > 2 && ts[1].Value == "." {
		if !r.wheelsTestType(file) || !finderGlobalAlias(pr, ts[0].Value, w.At) {
			return ""
		}

		ts = ts[2:]
	}

	if len(ts) < 8 || !strings.EqualFold(ts[0].Value, "model") || ts[1].Value != "(" || ts[2].Kind != parser.TokString || ts[3].Value != ")" || ts[4].Value != "." || !strings.EqualFold(ts[5].Value, "findOne") || ts[6].Value != "(" || ts[len(ts)-1].Value != ")" {
		return ""
	}

	if len(ts) != 8 && (len(ts) != 11 || !strings.EqualFold(ts[7].Value, "include") || ts[8].Value != "=" || ts[9].Kind != parser.TokString) {
		return ""
	}

	factory := r.ResolveFunc(file, "model", dir)

	path := r.wheelsFactoryReturn(factory, "model("+ts[2].Value+")", dir)
	if path == "" || strings.Contains(path, "|") || !r.isWheelsModel(path) || r.ResolveFunc(path, "findOne", dir) == nil {
		return ""
	}

	if association != "" {
		if len(ts) != 11 || !soleStringIs(ts[9:10], association) {
			return ""
		}

		def := r.associationFunc(path, association)
		if def == nil || !isWordText(def.ReturnComponent) {
			return ""
		}

		path = r.wheelsFactoryReturn(factory, `model("`+def.ReturnComponent+`")`, dir)
		if path == "" || strings.Contains(path, "|") || !r.isWheelsModel(path) {
			return ""
		}
	}

	if r.ResolveFunc(path, c.FuncName, dir) == nil {
		return ""
	}

	return path
}

func finderGlobalAlias(pr *parser.ParseResult, name string, before int) bool {
	writes := writesTo(pr.Assignments(), name, writeRule{compound: true, scopes: []string{"variables", "local", "arguments"}})

	return len(writes) == 1 && writes[0].At < before && wheelsTokens(writes[0].ValueText(pr.Content)) == wheelsTokens("application.wo")
}
