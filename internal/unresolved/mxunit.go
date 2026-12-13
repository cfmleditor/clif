package unresolved

import (
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// MXUnit's TestSuiteRunner calls TestCase() on either branch of the
// factory. TestCase applies decorators, so only suggest its public API.
func (a *annotator) mxunitCase(site *parser.CallSite) *Inference {
	const (
		runner  = "mxunit.framework.TestSuiteRunner"
		factory = "createTestCaseFromComponentOrComponentName"
		target  = "mxunit.framework.TestCase"
	)
	if len(site.Chain) != 0 || site.Caller == "" || !strings.EqualFold(a.pr.Extends, runner) {
		return nil
	}

	name := strings.TrimPrefix(strings.ToLower(site.Variable), "local.")

	w := a.flowWrite(site, name, int(site.StartByte))
	if w == nil || w.Op != parser.AssignSet {
		return nil
	}
	// Accept a single component reference argument and no further hops.
	sc := parser.NewScriptScanner(w.ValueText(a.pr.Content))
	if !strings.EqualFold(sc.NextSkipComments().Value, factory) || sc.NextSkipComments().Value != "(" {
		return nil
	}

	for {
		if sc.NextSkipComments().Kind != parser.TokIdent {
			return nil
		}

		t := sc.NextSkipComments()
		if t.Kind == parser.TokRParen {
			break
		}

		if t.Kind != parser.TokDot {
			return nil
		}
	}

	if sc.NextSkipComments().Kind != parser.TokEOF {
		return nil
	}

	writes := a.pr.Assignments()
	for i := range writes {
		root := writes[i].Target
		if at := strings.LastIndexByte(root, '.'); at >= 0 {
			root = root[at+1:]
		}

		if strings.EqualFold(root, factory) {
			return nil
		}
	}

	for i := range a.pr.Funcs {
		f := &a.pr.Funcs[i]
		if strings.EqualFold(f.Name, factory) {
			return nil
		}

		if strings.EqualFold(f.Name, site.Caller) {
			for j := range f.Arguments {
				if strings.EqualFold(f.Arguments[j].Name, factory) || strings.EqualFold(f.Arguments[j].Name, name) {
					return nil
				}
			}
		}
	}

	if !a.stubMethod("mxunit", runner, factory) || !a.stubMethod("mxunit", target, site.FuncName) {
		return nil
	}

	return inferred(ConfidenceMedium, "mxunit-test-case", target, "Inherited MXUnit factory calls TestCase() on either branch", "TestCase declares "+site.FuncName+"(), decorators can change the runtime receiver")
}
