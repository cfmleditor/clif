package unresolved

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/vfs"
)

func (a *annotator) indexedLocal(site *parser.CallSite, fsys vfs.FS) *Inference {
	source, ok := a.pr.IndexedLocalSource(site)
	if !ok {
		return nil
	}
	// ComponentPath picks the first resolvable alternative. Reject unions
	// before that lookup, including intermediate returns.
	single := func(component, dir string) string {
		if component == "" || strings.Contains(component, "|") || strings.HasPrefix(component, "$") {
			return ""
		}

		return a.resolver.ComponentPath(component, dir)
	}

	if len(source.Methods)+len(site.Chain) > 16 {
		return nil
	}

	dir := filepath.Dir(a.file)
	path := single(source.Component, dir)
	lookup := a.resolver.FuncLookup(dir)

	basis := []string{site.Variable + " has one observed value source"}
	for _, hops := range [][]string{source.Methods, site.Chain} {
		for _, hop := range hops {
			name := parser.CallHopName(hop)
			if path == "" || !a.visibleMethods(fsys, path, []string{name}) {
				return nil
			}

			ret := lookup(path, hop)
			if ret == "" && name != hop {
				ret = lookup(path, name)
			}

			owner := filepath.Base(path)

			path = single(ret, filepath.Dir(path))
			if path == "" {
				return nil
			}

			basis = append(basis, owner+"."+name+"() returns "+filepath.Base(path))
		}
	}

	if path == "" || !a.visibleMethods(fsys, path, []string{site.FuncName}) {
		return nil
	}

	return inferred(ConfidenceMedium, "indexed-local", path, basis...)
}
