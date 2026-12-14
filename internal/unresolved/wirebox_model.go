package unresolved

import (
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/vfs"
)

// An injection ID and a matching model API can identify the intended
// source even though the application may fail to construct the dependency.
func (a *annotator) wireboxModel(c *Call, site *parser.CallSite, fsys vfs.FS) *Inference {
	id, ok := missingComponent(c.Reason)
	if !ok || !strings.Contains(id, "@") || len(site.Chain) != 0 || site.Caller == "" {
		return nil
	}

	name := strings.TrimPrefix(strings.ToLower(site.Variable), "variables.")
	if name == "" || !strings.EqualFold(a.pr.PropertyInjection(name), id) {
		return nil
	}

	writes := a.pr.Assignments()
	for i := range writes {
		target := strings.ToLower(writes[i].Target)
		if target == name || target == "variables."+name || target == "local."+name {
			return nil
		}
	}

	path := a.resolver.UnregisteredModel(id, a.file)
	if path == "" {
		return nil
	}

	methods := a.receiverMethods(site)
	if len(methods) < 2 || !a.visibleMethods(fsys, path, methods) {
		return nil
	}

	return inferred(ConfidenceLow, "wirebox-model", path, "Property injects "+id, "Module disables automatic model mapping. Registration is unproven", describeMethods(methods))
}
