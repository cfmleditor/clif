package unresolved

import (
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/vfs"
)

func (a *annotator) localDI(site *parser.CallSite, fsys vfs.FS) *Inference {
	if len(site.Chain) != 0 || !strings.HasPrefix(strings.ToLower(site.Variable), "this.") {
		return nil
	}

	path := a.resolver.LocalFactoryDependency(a.pr, site.Variable)
	if path == "" || !a.visibleMethods(fsys, path, []string{site.FuncName}) {
		return nil
	}

	return inferred(ConfidenceLow, "local-di-factory", path, "init stores its same-named argument in "+site.Variable, "Matching DI/1 scan roots identify one model. Runtime construction is unverified")
}
