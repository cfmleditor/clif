package unresolved

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/frameworkapi"
	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/vfs"
)

// Follow a getter whose name differs from the component it returns.
// A matching receiver name can narrow the owners. Otherwise require
// multiple independent declarations that agree on the same source file.
func (a *annotator) getterReturn(site *parser.CallSite, fsys vfs.FS) *Inference {
	if len(site.Chain) != 1 || a.resolver.Index == nil {
		return nil
	}

	hop := site.Chain[0]
	name := parser.CallHopName(hop)

	expr, ok := parser.CallExpression(hop)
	if !ok || len(name) <= 3 || !strings.EqualFold(name[:3], "get") || evidenceTokens(expr) != evidenceTokens(name+"()") {
		return nil
	}

	// Bound work for common getter names. Never take a partial consensus.
	if a.resolver.Index.CountFunctions(name) > 32 {
		return nil
	}

	defs := a.resolver.Index.Lookup(name)
	root := receiverName(&parser.CallSite{Variable: site.Variable})

	var named []*parser.FunctionDef

	for _, d := range defs {
		if d.URI.IsFile() && getterOwner(root, fileuri.Path(d.URI)) {
			named = append(named, d)
		}
	}

	basis := "Multiple getter declarations agree on the return component"

	if len(named) > 0 {
		defs = named
		basis = site.Variable + " matches the getter owner"
	} else if len(defs) < 2 {
		return nil
	}

	path := a.sharedGetterTarget(defs, name, fsys)
	if path == "" {
		return nil
	}

	methods := a.receiverMethods(site)
	if !a.visibleMethods(fsys, path, methods) {
		return nil
	}

	return inferred(ConfidenceMedium, "getter-return", path, basis, name+"() returns "+filepath.Base(path), describeMethods(methods), "Receiver binding unverified")
}

func getterOwner(root, path string) bool {
	if len(root) > 2 && root[:2] == "in" && root[2] >= 'A' && root[2] <= 'Z' && nameAffinity(root[2:], path) {
		return true
	}

	return nameAffinity(root, path) || root != "" && strings.EqualFold(root+"s.cfc", filepath.Base(path))
}

func (a *annotator) sharedGetterTarget(defs []*parser.FunctionDef, name string, fsys vfs.FS) string {
	app := a.resolver.FindApplicationRoot(filepath.Dir(a.file))
	target := ""
	seen := map[string]bool{}

	for _, d := range defs {
		if !d.URI.IsFile() || d.ReturnComponent == "" || strings.Contains(d.ReturnComponent, "|") {
			return ""
		}

		for i := range d.Arguments {
			if d.Arguments[i].Required {
				return ""
			}
		}

		owner := fileuri.Path(d.URI)
		if a.resolver.FindApplicationRoot(filepath.Dir(owner)) != app || seen[owner] || frameworkapi.IsStub(owner) || !a.visibleMethods(fsys, owner, []string{name}) {
			return ""
		}

		seen[owner] = true

		path := a.resolver.ComponentPath(d.ReturnComponent, filepath.Dir(owner))
		if path == "" || a.resolver.FindApplicationRoot(filepath.Dir(path)) != app || frameworkapi.IsStub(path) || target != "" && target != path {
			return ""
		}

		target = path
	}

	return target
}
