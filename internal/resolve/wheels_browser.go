package resolve

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
)

// Wheels' BrowserClient gets its Java objects from BrowserTest. Limit the
// inference to the real client and the setup that wires those two arguments.
// The preset provides the API even when the project's jars are not indexed.
func (r *Resolver) wheelsBrowserField(pr *parser.ParseResult, field string) string {
	if (field != "page" && field != "context") || !pr.URI.IsFile() {
		return ""
	}

	file := fileuri.Path(pr.URI)
	if !strings.EqualFold(filepath.Base(file), "BrowserClient.cfc") {
		return ""
	}

	dir := filepath.Dir(file)
	if r.ComponentPath("wheels.wheelstest.BrowserClient", dir) != file {
		return ""
	}

	kind := "com.microsoft.playwright.Page"
	if field == "context" {
		kind = "com.microsoft.playwright.BrowserContext"
	}

	if r.Stubs.Path(kind) == "" {
		return ""
	}

	arg := argumentOf(pr, "init", field)
	if arg == nil || (arg.Type != "" && !strings.EqualFold(arg.Type, "any")) {
		return ""
	}

	scope, ok := funcScope(pr, "init")
	if !ok {
		return ""
	}

	writes := writesTo(pr.Assignments(), field, writeRule{scopes: []string{"variables"}, compound: true})
	if len(writes) == 2 && writes[0].Line < scope.Start && writes[0].HasLiteral && writes[0].Literal == "" {
		writes = writes[1:]
	}

	if len(writes) != 1 || writes[0].Line < scope.Start || writes[0].Line > scope.End || !strings.EqualFold(writes[0].Target, "variables."+field) || !strings.EqualFold(writes[0].ValueText(pr.Content), "arguments."+field) {
		return ""
	}

	setup := r.ComponentPath("wheels.wheelstest.BrowserTest", dir)
	if setup == "" {
		return ""
	}

	body := r.sourceMethods(setup)["$startbrowsercontext"].body

	prefix := wheelsTokens(`variables.$page=variables.$context.newPage();
 this.browser=new wheels.wheelstest.BrowserClient().init(page=variables.$page,context=variables.$context`)
	if !strings.Contains(body, prefix+",\t") && !strings.Contains(body, prefix+")\t") {
		return ""
	}

	return kind
}
