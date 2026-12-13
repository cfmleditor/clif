package unresolved

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/frameworkapi"
	"github.com/cfmleditor/clif/internal/parser"
)

// Older embedded copies of FrameworkSupertype delegate through an untyped
// controller. The bundled ColdBox contract suggests possible service APIs,
// but the embedded version and the actual injection are unknown.
func (a *annotator) controllerService(site *parser.CallSite) *Inference {
	if len(site.Chain) != 1 || !strings.HasSuffix(strings.ToLower(filepath.ToSlash(a.file)), "/coldbox/system/frameworksupertype.cfc") {
		return nil
	}

	expr, ok := parser.CallExpression(site.Chain[0])
	if !ok {
		return nil
	}

	var target string

	switch strings.ToLower(site.Variable + "." + expr) {
	case "controller.getrenderer()":
		target = "coldbox.system.web.Renderer"
	case "controller.getrequestservice()":
		target = "coldbox.system.web.services.RequestService"
	case "controller.getinterceptorservice()":
		target = "coldbox.system.web.services.InterceptorService"
	case "controller.getwirebox()":
		target = "coldbox.system.ioc.Injector"
	case "wirebox.getobjectpopulator()":
		target = "coldbox.system.core.dynamic.ObjectPopulator"
	default:
		return nil
	}

	if !strings.Contains(evidenceTokens(parser.ApplicationConstructor(a.pr.Content)), evidenceTokens(`property name="controller";`)) {
		return nil
	}

	for i := range a.pr.Funcs {
		f := &a.pr.Funcs[i]
		if strings.EqualFold(f.Name, site.Caller) {
			for j := range f.Arguments {
				if strings.EqualFold(f.Arguments[j].Name, site.Variable) {
					return nil
				}
			}
		}
	}

	writes := a.pr.Assignments()
	for i := range writes {
		name := strings.ToLower(writes[i].Target)
		if strings.EqualFold(strings.TrimPrefix(strings.TrimPrefix(name, "local."), "variables."), site.Variable) {
			return nil
		}
	}

	if !a.stubMethod("coldbox", target, site.FuncName) {
		return nil
	}

	return inferred(ConfidenceMedium, "coldbox-service", target, "FrameworkSupertype delegates through "+site.Variable+"."+expr, "Bundled ColdBox service declares "+site.FuncName+"()")
}

func (a *annotator) stubMethod(framework, target, method string) bool {
	path := a.resolver.ComponentPath(target, filepath.Dir(a.file))
	if path != "" && !frameworkapi.IsStub(path) {
		return false
	}

	stub := frameworkapi.For([]string{framework}).Path(target)

	src, ok := frameworkapi.StubText(stub)
	if !ok {
		return false
	}

	methods := parser.FunctionSpansOf(stub, src)
	for i := range methods {
		m := &methods[i]
		if strings.EqualFold(m.Name, method) && (m.Access == "" || strings.EqualFold(m.Access, "public")) {
			return true
		}
	}

	return false
}
