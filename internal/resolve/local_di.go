package resolve

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
)

// LocalFactoryDependency is provisional evidence only. Constructors in
// ordinary functions do not register beans in the application's container.
func (r *Resolver) LocalFactoryDependency(pr *parser.ParseResult, variable string) string {
	id, ok := strings.CutPrefix(strings.ToLower(variable), "this.")
	if !ok || id == "" || len(id) > 128 || strings.ContainsAny(id, ".[") || !pr.URI.IsFile() {
		return ""
	}

	arg := argumentOf(pr, "init", id)
	if arg == nil || arg.Default != nil || arg.Component != "" || arg.Type != "" && !strings.EqualFold(arg.Type, "any") || !storesConstructorParam(pr, variable, id) {
		return ""
	}

	file := fileuri.Path(pr.URI)

	if r.Index == nil || len(r.owner().InferArgsFiles) == 0 || r.ConstructorLookup(file) != nil {
		return ""
	}

	files := r.callerFiles("ioc")
	if exceedsCallerLimit(len(files), r.CallerInferenceLimits.MaxConstructorFiles) {
		return ""
	}

	target := ""

	for _, path := range files {
		text, err := r.readText(path)
		if err != nil {
			return ""
		}

		if parser.IndexFold(text, "framework.ioc") < 0 {
			continue
		}

		calls := beanCalls(text)
		for i := range calls {
			c := &calls[i]
			if c.method != "new" || !strings.EqualFold(c.component, "framework.ioc") {
				continue
			}

			p := diConfig(diArgument(c.args, "config", 1))

			p.roots = r.diFolders(diArgument(c.args, "folders", 0), path)
			if !p.discovers(file) {
				continue
			}

			if p.blocked || len(p.entries[id]) > 0 || !r.isDI1(c.component, filepath.Dir(path)) {
				return ""
			}

			pr := r.handlerParse(path)
			if pr == nil || !localFactoryUnchanged(pr, calls, c) {
				return ""
			}

			candidate := p.indexedDependency(r, id)
			if candidate == "" || target != "" && !samePath(candidate, target) {
				return ""
			}

			target = candidate
		}
	}

	return target
}

// The name can be the filename or that name followed by the singular
// directory. Query the index by possible prefixes rather than walking roots.
func (p *diPolicy) indexedDependency(r *Resolver, id string) string {
	target := ""

	for end := len(id); end > 0; end-- {
		if p.omitAliases && end < len(id) {
			break
		}

		for _, path := range r.Index.FindFilesByBasename(id[:end]) {
			if !p.discovers(path) {
				continue
			}

			folder := strings.ToLower(filepath.Base(filepath.Dir(path)))

			singular := p.singular(folder)
			if end < len(id) && id[end:] != singular {
				continue
			}

			if target != "" && !samePath(target, path) {
				return ""
			}

			target = path
		}
	}

	return target
}

func localFactoryUnchanged(pr *parser.ParseResult, calls []beanCall, factory *beanCall) bool {
	scope := pr.FuncScopeAt(int(factory.line))
	if scope.Name == "" {
		return false
	}

	for i := range calls {
		c := &calls[i]
		if c == factory || !strings.EqualFold(c.receiver, factory.receiver) || int(c.line) < scope.Start || int(c.line) > scope.End {
			continue
		}
		// An explicit registration or constructor override can replace
		// the convention. Leave the whole factory uncertain.
		if c.method != "getbean" || len(c.args) > 1 {
			return false
		}
	}

	return true
}

// Only an unchanged constructor parameter stored directly in the field
// connects the inferred dependency to later method calls.
func storesConstructorParam(pr *parser.ParseResult, variable, id string) bool {
	writes := pr.Assignments()
	found := false

	for i := range writes {
		w := &writes[i]
		inInit := strings.EqualFold(pr.FuncScopeAt(w.Line).Name, "init")

		target := strings.ToLower(w.Target)
		if inInit && (target == id || target == "local."+id || target == "arguments."+id) {
			return false
		}

		if !strings.EqualFold(target, variable) {
			continue
		}

		if found || !inInit || w.Op != parser.AssignSet {
			return false
		}

		param := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(w.ValueText(pr.Content))), "arguments.")
		if param != id {
			return false
		}

		found = true
	}

	return found
}
