package unresolved

import (
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/vfs"
)

func (a *annotator) localDI(site *parser.CallSite, fsys vfs.FS) *Inference {
	if len(site.Chain) != 0 {
		return nil
	}

	key := strings.ToLower(site.Variable)
	if !strings.HasPrefix(key, "this.") {
		return nil
	}

	if a.localDICache == nil {
		a.localDICache = make(map[string]string)
	}

	path, cached := a.localDICache[key]
	if !cached {
		path = a.resolver.LocalFactoryDependency(a.pr, site.Variable)
		a.localDICache[key] = path
	}

	if path == "" || !a.visibleMethods(fsys, path, []string{site.FuncName}) {
		return nil
	}

	return inferred(ConfidenceLow, "local-di-factory", path, "init stores its same-named argument in "+site.Variable, "Matching DI/1 scan roots identify one model. Runtime construction is unverified")
}
