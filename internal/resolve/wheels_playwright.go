package resolve

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
)

// Wheels loads Playwright through reflection and a Java proxy. Check the
// specific handoffs before accepting a method on one of those Java objects.
func (r *Resolver) wheelsPlaywright(call *parser.CallSite, pr *parser.ParseResult) string {
	const pkg = "com.microsoft.playwright."
	if pr == nil || len(call.Chain) != 0 || !call.HasSpan || !pr.URI.IsFile() || r.Stubs.Path(pkg+"Page") == "" {
		return ""
	}

	file := fileuri.Path(pr.URI)
	dir := filepath.Dir(file)
	component := func(name string) string { return r.ComponentPath("wheels.wheelstest."+name, dir) }

	// Initialisation and teardown may clear these fields, but a reset
	// inside the caller invalidates the evidence for its receiver.
	if field, ok := strings.CutPrefix(strings.ToLower(call.Variable), "variables."); ok {
		for _, w := range writesTo(pr.Assignments(), field, writeRule{scopes: []string{"variables"}}) {
			if w.HasLiteral && w.Literal == "" && strings.EqualFold(pr.FuncScopeAt(w.Line).Name, call.Caller) {
				return ""
			}
		}
	}

	method := strings.ToLower(call.FuncName)
	switch strings.ToLower(call.Variable) {
	case "arguments.dialog":
		if (method != "message" && method != "dismiss" && method != "accept") || !strings.EqualFold(call.Caller, "accept") || component("DialogConsumer") != file {
			return ""
		}

		arg := argumentOf(pr, "accept", "dialog")
		if arg == nil || !arg.Required || !strings.EqualFold(arg.Type, "any") || len(writesTo(pr.Assignments(), "dialog", writeRule{scopes: []string{"arguments"}, compound: true})) > 0 {
			return ""
		}

		body := r.sourceMethods(component("BrowserClient"))["$registerdialoglistener"].body
		if strings.Contains(body, wheelsTokens(`var consumer=new wheels.wheelstest.DialogConsumer(state=state,action=action);
 variables.$dialogProxy=createDynamicProxy(consumer,["java.util.function.Consumer"]);
 variables.page.onDialog(variables.$dialogProxy);`)) {
			return pkg + "Dialog"
		}
	case "variables.$playwright":
		if (method == "chromium" || method == "firefox" || method == "webkit") && strings.EqualFold(call.Caller, "$getBrowserType") && component("BrowserLauncher") == file {
			source := sourceInfo{content: pr.Content}
			if playwrightFactory(&source) {
				return pkg + "Playwright"
			}
		}
	case "variables.$browser", "variables.$context":
		if !strings.EqualFold(call.Caller, "$startBrowserContext") || component("BrowserTest") != file {
			return ""
		}

		context := strings.EqualFold(call.Variable, "variables.$context")
		if context && method != "newpage" || !context && method != "newcontext" {
			return ""
		}

		if !playwrightField(pr.Assignments(), pr.Content, "$launcher", "$ensureLauncher()") || !playwrightField(pr.Assignments(), pr.Content, "$browser", "variables.$launcher.acquireBrowser(engine=this.browserEngine)") {
			return ""
		}

		launcher := r.sourceInfo(component("BrowserLauncher"))
		if !playwrightBrowser(pr, &launcher) {
			return ""
		}

		if !context {
			return pkg + "Browser"
		}

		if playwrightField(pr.Assignments(), pr.Content, "$context", "variables.$browser.newContext()", "variables.$browser.newContext(contextOpts)") {
			return pkg + "BrowserContext"
		}
	}

	return ""
}

// Follow the launcher from beforeAll through the worker thread and back.
func playwrightBrowser(pr *parser.ParseResult, launcher *sourceInfo) bool {
	setup := wheelsMethods(pr.Content, pr.FunctionSpans())

	ensure := setup["$ensurelauncher"].body
	if !strings.Contains(ensure, wheelsTokens("var l=new wheels.wheelstest.BrowserLauncher();")) ||
		!strings.Contains(ensure, wheelsTokens("application.$wheelsBrowserLauncher=l;")) ||
		!strings.HasSuffix(ensure, wheelsTokens("return application.$wheelsBrowserLauncher;")) ||
		!strings.Contains(setup["beforeall"].body, wheelsTokens("variables.$browser=variables.$launcher.acquireBrowser(engine=this.browserEngine);")) {
		return false
	}

	if !playwrightFactory(launcher) {
		return false
	}

	methods := launcher.methodMap()
	guard := methods["$launchbrowserguarded"].body
	launch := methods["$launchbrowser"].body

	return strings.Contains(methods["acquirebrowser"].body, wheelsTokens("return $launchBrowserGuarded(")) &&
		strings.Contains(guard, wheelsTokens("live=$launchBrowser(engine=attributes.engine);")) &&
		strings.Contains(guard, wheelsTokens("thread.launchResult=live;")) &&
		strings.Contains(guard, wheelsTokens("return finished.launchResult;")) &&
		strings.HasSuffix(launch, wheelsTokens("return browser;")) &&
		strings.Contains(launch, wheelsTokens(`var browserType=$getBrowserType(engine=arguments.engine);
 var launchMethod=$findZeroArgMethod(klass=browserType.getClass(),name="launch");
 browser=launchMethod.invoke(browserType,javaCast("Object[]",[]));`))
}

func playwrightFactory(src *sourceInfo) bool {
	body := src.methodMap()["$launchbrowser"].body

	const invoke = `createMethod.invoke(javaCast("null",""),javaCast("Object[]",[]))`

	return strings.Contains(body, wheelsTokens(`var playwrightClass=variables.$classLoader.loadClass("com.microsoft.playwright.Playwright");
 var createMethod=$findZeroArgMethod(klass=playwrightClass,name="create");
 variables.$playwright=`+invoke+";")) && playwrightField(src.assignments(), src.content, "$playwright", invoke)
}

// Empty initialisation and teardown are normal. Every other write must
// produce the same kind of object.
func playwrightField(writes []parser.Assignment, content, field string, values ...string) bool {
	found := false

	for _, w := range writesTo(writes, field, writeRule{scopes: []string{"variables"}, compound: true}) {
		if w.Op != parser.AssignSet || !strings.EqualFold(w.Target, "variables."+field) {
			return false
		}

		if w.HasLiteral && w.Literal == "" {
			continue
		}

		value := wheelsTokens(w.ValueText(content))
		match := false

		for _, rhs := range values {
			if value == wheelsTokens(rhs) {
				match = true

				break
			}
		}

		if !match {
			return false
		}

		found = true
	}

	return found
}
