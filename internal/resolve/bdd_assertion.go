package resolve

import (
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
)

// TestBox discovers suites by calling run before beforeAll. Only deferred
// spec bodies run after the hook. A direct call in run cannot use it.
func (r *Resolver) bddAssertion(pr *parser.ParseResult, c *parser.CallSite, registrar *parser.FunctionDef, dir string) *parser.FunctionDef {
	if !c.HasSpan || int(c.StartByte) >= len(pr.Content) {
		return nil
	}

	self := fileuri.Path(pr.URI)

	hook := r.ResolveFunc(self, "beforeAll", dir)
	if hook == nil || hook.URI != pr.URI || len(hook.Arguments) != 0 {
		return nil
	}

	setup := r.sourceMethods(self)["beforeall"]
	if !setup.public || assertionRegistrationCount(setup.body) != 1 {
		return nil
	}

	name := bddAssertionClass(setup.body)
	if name == "" || !r.assertionChainStable(self, hook, registrar, &setup) {
		return nil
	}

	api := r.sourceMethods(fileuri.Path(registrar.URI))["addassertions"]
	if !strings.Contains(api.body, wheelsTokens(`if(isSimpleValue(arguments.assertions)){oAssertions=new "#arguments.assertions#"();}`)) || !strings.HasSuffix(api.body, wheelsTokens(`var methodArray=structKeyArray(oAssertions);for(var thisMethod in methodArray){this.$assert[thisMethod]=oAssertions[thisMethod];}return this;`)) {
		return nil
	}

	for _, name := range []string{"it", "addAssertions"} {
		if len(writesTo(pr.Assignments(), name, writeRule{compound: true, scopes: []string{"variables", "local", "this", "arguments"}})) > 0 {
			return nil
		}
	}

	it := r.ResolveFunc(self, "it", dir)
	if it == nil || it.URI != registrar.URI || !r.inSpecBody(pr, int(c.StartByte)) {
		return nil
	}

	path := r.ComponentPath(name, dir)
	if path == "" || !r.sourceMethods(path)[strings.ToLower(c.FuncName)].public {
		return nil
	}

	return r.ResolveFunc(path, c.FuncName, dir)
}

func (r *Resolver) inSpecBody(pr *parser.ParseResult, at int) bool {
	closures := r.closuresOf(pr)
	for i := range closures {
		span := &closures[i]
		if at <= span.from || at >= span.to {
			continue
		}

		provider := pr.InnermostCallAround(span.functionFrom, span.to)
		if provider == nil || provider.Variable != "" || provider.Component != "" || !strings.EqualFold(provider.FuncName, "it") {
			continue
		}

		args := allTokens(pr.Content[provider.StartByte:span.functionFrom])
		if len(args) == 4 && args[1].Kind == parser.TokLParen && args[2].Kind == parser.TokString && args[3].Kind == parser.TokComma {
			return true
		}
	}

	return false
}

// Require an unconditional final registration after simple field
// initializers. Reject branches, early exits and dynamic class paths.
func bddAssertionClass(body string) string {
	ts := producerTokens(body)
	if len(ts) < 5 {
		return ""
	}

	prefix, call := ts[:len(ts)-5], ts[len(ts)-5:]

	name := diString(call[2:3])
	if !isDottedName(name) || wheelsTokens(producerText(call)) != wheelsTokens(`addAssertions("`+name+`");`) {
		return ""
	}

	for len(prefix) > 0 {
		if len(prefix) < 6 || prefix[0].Value != "variables" || prefix[1].Kind != parser.TokDot || prefix[2].Kind != parser.TokIdent || prefix[3].Kind != parser.TokEquals {
			return ""
		}

		end := 4
		for end < len(prefix) && prefix[end].Kind != parser.TokSemicolon {
			if prefix[end].Kind == parser.TokLBrace || prefix[end].Kind == parser.TokRBrace || strings.Contains(prefix[end].Value, "#") {
				return ""
			}

			end++
		}

		if end == len(prefix) {
			return ""
		}

		prefix = prefix[end+1:]
	}

	return name
}
