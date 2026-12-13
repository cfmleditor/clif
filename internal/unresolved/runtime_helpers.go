package unresolved

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/vfs"
)

// An interceptor is augmented only when installed through FW/1's bean
// proxy. Check the actual injection and implementation in this workspace.
func (a *annotator) interceptorHelper(site *parser.CallSite, fsys vfs.FS) *Inference {
	var hook, registration string

	switch strings.ToLower(site.Caller + "." + site.FuncName) {
	case "around.proceed":
		hook = "augmentAroundInterceptor"
		registration = `arguments.interceptor.bean._inject("proceed",_proceed);`
	case "before.translateargs", "after.translateargs", "around.translateargs":
		hook = "augmentInterceptor"
		registration = `arguments.interceptor.bean._inject("translateArgs",_translateArgs,"private");`
	default:
		return nil
	}

	open, _, ok := parser.ComponentDeclarationBounds(a.pr.Content)
	if !ok || !strings.Contains(evidenceTokens(a.pr.Content[:open]), evidenceTokens(`extends="interceptor"`)) {
		return nil
	}

	path := a.resolver.ComponentPath("framework.beanProxy", filepath.Dir(a.file))
	if path == "" {
		return nil
	}

	src, err := vfs.ReadString(fsys, path)
	if err != nil {
		return nil
	}

	implementation := "_" + site.FuncName
	defined, installed := false, false

	methods := parser.FunctionSpansOf(path, src)
	for i := range methods {
		m := &methods[i]
		if strings.EqualFold(m.Name, implementation) {
			defined = true
		}

		if strings.EqualFold(m.Name, hook) && strings.Contains(evidenceTokens(m.BodyText(src)), evidenceTokens(registration)) {
			installed = true
		}
	}

	if !defined || !installed {
		return nil
	}

	return inferred(ConfidenceMedium, "fw1-interceptor", path, hook+" installs "+implementation+" as "+site.FuncName, "Runtime interceptor registration unverified")
}

// CommandBox commands and tasks may receive their helpers at runtime.
// Require both the injected package service and its descriptor API.
func (a *annotator) commandHelper(site *parser.CallSite) *Inference {
	if len(site.Chain) != 0 {
		return nil
	}

	target := "commandbox.system.BaseCommand"

	switch strings.ToLower(site.Variable + "." + site.FuncName) {
	case ".getcwd", ".error", ".confirm", ".command":
	case "filesystemutil.createmapping":
		target = "commandbox.system.util.FileSystem"
	default:
		return nil
	}

	if !strings.Contains(evidenceTokens(parser.ApplicationConstructor(a.pr.Content)), evidenceTokens(`property name="packageService" inject="PackageService";`)) {
		return nil
	}

	check, read := false, false

	for i := range a.calls {
		c := &a.calls[i]
		if len(c.Chain) != 0 || !strings.EqualFold(c.Variable, "packageService") {
			continue
		}

		switch strings.ToLower(c.FuncName) {
		case "ispackage":
			check = true
		case "readpackagedescriptor":
			read = true
		}
	}

	if !check || !read || !a.stubMethod("commandbox", target, site.FuncName) {
		return nil
	}

	return inferred(ConfidenceMedium, "commandbox-helper", target, "Injected PackageService checks and reads the package descriptor", "Bundled CommandBox API declares "+site.FuncName+"()", "Runtime helper installation unverified")
}
