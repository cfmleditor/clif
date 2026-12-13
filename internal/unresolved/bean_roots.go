package unresolved

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/vfs"
)

// A short bean name can collide with a class outside the directories
// scanned by this particular factory. Keep this provisional because aliases,
// filters and later registrations can change the runtime selection.
func (a *annotator) factoryBean(c *Call, site *parser.CallSite, fsys vfs.FS) *Inference {
	bean, ok := methodMissingFrom(c.Reason)
	if !ok || site.Caller == "" || site.Variable == "" || len(site.Chain) != 0 || strings.ContainsAny(bean, "./\\#") || a.resolver.Index == nil {
		return nil
	}

	w := a.flowWrite(site, site.Variable, int(site.StartByte))
	if w == nil || !w.Local || w.Op != parser.AssignSet {
		return nil
	}

	expr := w.ValueText(a.pr.Content)
	sc := parser.NewScriptScanner(expr)

	first := sc.NextSkipComments()
	if first.Kind != parser.TokIdent {
		return nil
	}

	factory := first.Value
	if strings.EqualFold(factory, "variables") && sc.NextSkipComments().Value == "." {
		field := sc.NextSkipComments()
		if field.Kind != parser.TokIdent {
			return nil
		}

		factory += "." + field.Value
	}

	if evidenceTokens(expr) != evidenceTokens(factory+`.getBean("`+bean+`")`) {
		return nil
	}

	roots := a.factoryRoots(site, factory, w.At)
	if len(roots) == 0 {
		return nil
	}

	target := ""

	for _, path := range a.resolver.Index.FindFilesByBasename(bean) {
		for _, root := range roots {
			if rel, ok := relativePath(root, path); ok && !isOutside(rel) {
				if target != "" && path != target {
					return nil
				}

				target = path
			}
		}
	}

	if target == "" || !a.visibleMethods(fsys, target, a.receiverMethods(site)) {
		return nil
	}

	return inferred(ConfidenceMedium, "fw1-bean-root", target, "Literal getBean lookup on "+factory, "Only matching component under the factory scan roots", "Runtime registration unverified")
}

func (a *annotator) factoryRoots(site *parser.CallSite, name string, before int) []string {
	var init *parser.Assignment

	writes := a.pr.Assignments()
	for i := range writes {
		w := &writes[i]
		if !strings.EqualFold(w.Target, name) {
			continue
		}

		scope := a.pr.FuncScopeAt(w.Line)
		if !strings.EqualFold(scope.Name, site.Caller) && (!strings.HasPrefix(strings.ToLower(name), "variables.") || !strings.EqualFold(scope.Name, "setup")) {
			continue
		}

		if init != nil || w.Op != parser.AssignSet || w.Value[1] > before {
			return nil
		}

		init = w
	}

	if init == nil {
		return nil
	}

	sc := parser.NewScriptScanner(init.ValueText(a.pr.Content))
	for _, part := range []string{"new", "framework", ".", "ioc", "("} {
		if !strings.EqualFold(sc.NextSkipComments().Value, part) {
			return nil
		}
	}

	dirs := sc.NextSkipComments()
	if dirs.Kind != parser.TokString || len(dirs.Value) < 3 || strings.ContainsAny(dirs.Value, "#\\.") {
		return nil
	}

	if end := sc.NextSkipComments().Value; end != "," && end != ")" {
		return nil
	}

	mappings := a.resolver.EffectiveMappings(filepath.Dir(a.file))

	var roots []string

	for dir := range strings.SplitSeq(dirs.Value[1:len(dirs.Value)-1], ",") {
		dir = strings.TrimSpace(dir)
		if !strings.HasPrefix(dir, "/") || len(dir) < 2 {
			return nil
		}

		first, rest, _ := strings.Cut(dir[1:], "/")
		mapped := false

		for key, path := range mappings {
			if strings.EqualFold(strings.Trim(key, "/"), first) {
				roots = append(roots, filepath.Join(path, rest))
				mapped = true
			}
		}

		if !mapped {
			for _, workspace := range a.resolver.WorkspaceFolders {
				roots = append(roots, filepath.Join(workspace, dir[1:]))
			}
		}
	}

	return roots
}
