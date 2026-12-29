package unresolved

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/vfs"
)

// A zero-argument getter can name the component on which the final
// method is called. Its return type and the root binding remain unproven.
func (a *annotator) getterSource(c *Call, site *parser.CallSite, fsys vfs.FS) *Inference {
	if len(site.Chain) == 0 || c.CandidateCount != len(c.Candidates) || len(c.Candidates) == 0 {
		return nil
	}

	hop := site.Chain[len(site.Chain)-1]
	expr, ok := parser.CallExpression(hop)

	name := parser.CallHopName(hop)
	if !ok || len(name) <= 3 || !strings.EqualFold(name[:3], "get") || evidenceTokens(expr) != evidenceTokens(name+"()") {
		return nil
	}

	var matches []string

	for i := range c.Candidates {
		path := c.Candidates[i].File
		if nameAffinity(name[3:], path) {
			matches = append(matches, path)
		}
	}

	basis := name + "() names one candidate"

	if len(matches) > 1 {
		root := a.resolver.FindApplicationRoot(filepath.Dir(a.file))
		if root == "" {
			return nil
		}

		var local []string

		for _, path := range matches {
			if a.resolver.FindApplicationRoot(filepath.Dir(path)) == root {
				local = append(local, path)
			}
		}

		matches = local
		basis = name + "() names one candidate in this application"
	}

	methods := a.receiverMethods(site)
	if len(matches) != 1 || !a.visibleMethods(fsys, matches[0], methods) {
		return nil
	}

	return inferred(ConfidenceMedium, "getter-source", matches[0], basis, describeMethods(methods))
}

// A template may construct the same type in several branches. Require
// every write to the root to name that same sibling component.
func (a *annotator) nestedCallback(site *parser.CallSite, fsys vfs.FS) *Inference {
	if len(site.Chain) != 0 || site.Caller != "" || !strings.EqualFold(filepath.Ext(a.file), ".cfm") || strings.Count(site.Variable, ".") != 2 {
		return nil
	}

	parts := strings.Split(strings.ToLower(site.Variable), ".")
	class := ""

	writes := a.pr.Assignments()
	for i := range writes {
		w := &writes[i]

		target := strings.ToLower(w.Target)
		if strings.HasPrefix(target, parts[0]+"."+parts[1]+".") || target == parts[0]+"."+parts[1] {
			return nil
		}

		if target != parts[0] {
			continue
		}

		name := literalOwner(w.ValueText(a.pr.Content))
		if name == "" || w.Op != parser.AssignSet || class == "" && w.At >= int(site.StartByte) || class != "" && !strings.EqualFold(class, name) {
			return nil
		}

		class = name
	}

	if class == "" {
		return nil
	}

	dir := filepath.Dir(a.file)

	path := a.resolver.ComponentPath(class, dir)
	if path == "" || filepath.Dir(path) != dir {
		return nil
	}

	source, err := vfs.ReadString(fsys, path)
	if err != nil {
		return nil
	}

	prop := "this." + parts[1]
	value := ""

	fields := parser.AssignmentsOf(path, source)
	for i := range fields {
		w := &fields[i]

		target := strings.ToLower(w.Target)
		if strings.HasPrefix(target, prop+".") {
			return nil
		}

		if target == prop {
			constructor := parser.ApplicationConstructor(source)
			if value != "" || w.Op != parser.AssignSet || w.At < 0 || w.At >= len(constructor) || constructor[w.At] == ' ' {
				return nil
			}

			value = w.ValueText(source)
		}
	}

	if !literalCallback(value, parts[2], site.FuncName) {
		return nil
	}

	return inferred(ConfidenceMedium, "nested-callback", path, "Constructed "+class, prop+"."+parts[2]+"."+site.FuncName+" is a literal callback")
}

func literalOwner(src string) string {
	sc := parser.NewScriptScanner(src)

	first := sc.NextSkipComments()
	if first.Kind != parser.TokIdent {
		return ""
	}

	var name string

	switch strings.ToLower(first.Value) {
	case "new":
		t := sc.NextSkipComments()
		if t.Kind != parser.TokIdent || sc.NextSkipComments().Value != "(" {
			return ""
		}

		name = t.Value
	case "entitynew":
		if sc.NextSkipComments().Value != "(" {
			return ""
		}

		t := sc.NextSkipComments()
		if t.Kind != parser.TokString || len(t.Value) < 3 {
			return ""
		}

		name = t.Value[1 : len(t.Value)-1]

		check := parser.NewScriptScanner(name)
		if n := check.NextSkipComments(); n.Kind != parser.TokIdent || n.Value != name {
			return ""
		}
	default:
		return ""
	}

	if sc.NextSkipComments().Value != ")" || sc.NextSkipComments().Kind != parser.TokEOF {
		return ""
	}

	return name
}

// Only single-entry struct literals, with no duplicate or computed keys.
func literalCallback(value, key, method string) bool {
	sc := parser.NewScriptScanner(value)
	for _, name := range []string{key, method} {
		if sc.NextSkipComments().Value != "{" {
			return false
		}

		t := sc.NextSkipComments()
		if !strings.EqualFold(strings.Trim(t.Value, "\"'"), name) {
			return false
		}

		if sep := sc.NextSkipComments().Value; sep != ":" && sep != "=" {
			return false
		}
	}

	rest := value[sc.PeekSkipComments().Offset:]

	tokens := evidenceTokens(rest)
	if !strings.HasPrefix(tokens, evidenceTokens("function(){")) && !strings.HasPrefix(tokens, evidenceTokens("()=>")) {
		return false
	}

	depth := 0

	for {
		t := sc.NextSkipComments()
		switch t.Kind {
		case parser.TokEOF:
			return false
		case parser.TokLBrace, parser.TokLParen, parser.TokLBracket:
			depth++
		case parser.TokRBrace, parser.TokRParen, parser.TokRBracket:
			if depth == 0 {
				return t.Value == "}" && sc.NextSkipComments().Value == "}" && sc.NextSkipComments().Kind == parser.TokEOF
			}

			depth--
		default:
			if t.Kind == parser.TokComma && depth == 0 {
				return false
			}
		}
	}
}

// A call through a settings alias can refer to an earlier Java object
// installation. The initializer may not run, so keep ownership unproven.
func (a *annotator) runtimeReceiver(site *parser.CallSite) *Inference {
	if len(site.Chain) > 0 {
		hop, ok := parser.CallExpression(site.Chain[len(site.Chain)-1])
		if ok && strings.EqualFold(site.FuncName, "getName") && evidenceTokens(hop) == evidenceTokens("getClass()") {
			return inferred(ConfidenceLow, "java-reflection", "java.lang.Class", "getClass().getName()", "A user-defined getClass could return a different type")
		}

		return nil
	}

	switch strings.ToLower(site.FuncName) {
	case "gensalt", "hashpw", "checkpw":
	default:
		return nil
	}

	alias, field, ok := strings.Cut(strings.ToLower(site.Variable), ".")
	if !ok || field != "bcrypt" {
		return nil
	}

	writes := a.pr.Assignments()
	scope := a.pr.FuncScopeAt(int(site.Line))
	owner := ""

	for i := range writes {
		w := &writes[i]
		if w.At >= int(site.StartByte) || scope.Start >= 0 && w.Line < scope.Start || !strings.EqualFold(w.Target, alias) {
			continue
		}

		owner = strings.ToLower(w.ValueText(a.pr.Content))
	}

	if !strings.HasPrefix(owner, "variables.") {
		return nil
	}

	found := false

	for i := range writes {
		w := &writes[i]
		if strings.EqualFold(w.Target, owner+"."+field) {
			if found || w.Op != parser.AssignSet || evidenceTokens(w.ValueText(a.pr.Content)) != evidenceTokens(`createObject("java","BCrypt").init()`) {
				return nil
			}

			found = true
		}
	}

	if !found {
		return nil
	}

	return inferred(ConfidenceMedium, "bcrypt-api", "BCrypt", alias+" aliases "+owner, "Java BCrypt initializer on "+owner+"."+field)
}
