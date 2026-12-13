package unresolved

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/vfs"
)

func (a *annotator) collectionChoice(site *parser.CallSite, fsys vfs.FS) *Inference {
	if site.Caller == "" || len(site.Chain) > 1 || strings.Contains(site.Variable, ".") {
		return nil
	}

	source, _ := a.loopSource(site, site.Variable, int(site.StartByte))
	if source == "" {
		return nil
	}

	w := a.flowWrite(site, strings.ToLower(source), int(site.StartByte))
	if w == nil || !w.Local || w.Op != parser.AssignSet {
		return nil
	}

	loop := a.flowWrite(site, site.Variable, int(site.StartByte))
	if loop == nil || w.Value[1] > loop.At {
		return nil
	}
	// Reject any intervening use that might change the collection.
	sc := parser.NewScriptScanner(a.pr.Content[w.Value[1]:loop.At])
	for token := sc.NextSkipComments(); token.Kind != parser.TokEOF; token = sc.NextSkipComments() {
		if strings.EqualFold(token.Value, source) {
			return nil
		}
	}

	owner, path := a.resolver.CollectionChoice(w.ValueText(a.pr.Content))
	if path == "" {
		return nil
	}

	basis := []string{filepath.Base(owner) + " returns a collection or selects one of its members", "Both branches yield " + filepath.Base(path), "Provider binding unverified"}

	if len(site.Chain) == 1 {
		hop := site.Chain[0]
		name := parser.CallHopName(hop)

		expr, ok := parser.CallExpression(hop)
		if !ok || evidenceTokens(expr) != evidenceTokens(name+"()") || !a.visibleMethods(fsys, path, []string{name}) {
			return nil
		}

		fd := a.resolver.LookupFuncWithExtends(path, name)
		if fd == nil || fd.ReturnComponent == "" || strings.Contains(fd.ReturnComponent, "|") {
			return nil
		}

		path = a.resolver.ComponentPath(fd.ReturnComponent, filepath.Dir(path))
		if path == "" {
			return nil
		}

		basis = append(basis, name+"() returns "+filepath.Base(path))
	}

	if !a.visibleMethods(fsys, path, []string{site.FuncName}) {
		return nil
	}

	return inferred(ConfidenceMedium, "collection-choice", path, basis...)
}
