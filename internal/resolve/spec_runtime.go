package resolve

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
)

// The TestBox aroundEach hook receives a spec whose body is the
// continuation. Only that argument, in the hook itself, has this contract.
func (r *Resolver) specBodyCallback(pr *parser.ParseResult, c *parser.CallSite) bool {
	if !strings.EqualFold(c.FuncName, "body") || len(c.Chain) != 0 || pr == nil || !c.HasSpan || !pr.URI.IsFile() {
		return false
	}

	file := fileuri.Path(pr.URI)
	if strings.EqualFold(filepath.Base(file), "BaseSpec.cfc") && testBoxSystem(filepath.Dir(file)) {
		methods := r.sourceMethods(file)

		body := methods["generatearoundeachclosuresstack"].body
		if !strings.Contains(body, wheelsTokens("body:generateAroundEachClosuresStack(")) {
			return false
		}

		if strings.EqualFold(c.Caller, "aroundStub") && strings.EqualFold(c.Variable, "arguments.spec") {
			return argumentOf(pr, c.Caller, "spec") != nil
		}

		if strings.EqualFold(c.Caller, "generateAroundEachClosuresStack") && strings.EqualFold(c.Variable, "nextClosure") {
			return strings.Contains(body, wheelsTokens("thread.closures=arguments.closures;")) && strings.Count(body, wheelsTokens("nextClosure=")) == 1 && strings.Contains(body, wheelsTokens("var nextClosure=thread.closures[arguments.closureIndex];"))
		}
	}

	name := strings.TrimPrefix(strings.ToLower(c.Variable), "arguments.")
	if name == "" || strings.Contains(name, ".") {
		return false
	}

	closure, parameter := r.closureParameter(pr, int(c.StartByte), name)
	if closure == nil || parameter != 0 || !callbackParameterStable(pr.Content, closure.from, int(c.StartByte), name) {
		return false
	}

	provider := pr.InnermostCallAround(closure.functionFrom, closure.to)
	if provider == nil || provider.Variable != "" || len(provider.Chain) != 0 || !strings.EqualFold(provider.FuncName, "aroundEach") || hasWrittenFunc(pr, "aroundEach") {
		return false
	}

	if !strings.EqualFold(pr.Extends, "org.lucee.cfml.test.LuceeTestCase") && !strings.EqualFold(pr.Extends, "wheels.WheelsTest") && !r.extendsReaches(file, "testbox.system.BaseSpec", "/testbox/system/basespec.cfc") {
		return false
	}

	// A reassignment of the callback member also invalidates the contract.
	if strings.Contains(wheelsTokens(pr.Content[closure.from:c.StartByte]), wheelsTokens(name+".body=")) {
		return false
	}

	if !provider.HasSpan || int(provider.EndByte) > len(pr.Content) || provider.StartByte >= provider.EndByte {
		return false
	}

	tokens := allTokens(pr.Content[provider.StartByte:provider.EndByte])
	if len(tokens) < 3 || tokens[1].Kind != parser.TokLParen || tokens[len(tokens)-1].Kind != parser.TokRParen {
		return false
	}

	pieces := producerSplit(tokens[2 : len(tokens)-1])

	return callbackParameterName(pieces, int(provider.StartByte), closure.functionFrom, []string{"body", "data"}) == "body"
}

// TestBox registers beforeEach and afterEach functions on suite records.
// Check the registration and the corresponding runner in the same distribution.
func (r *Resolver) suiteLifecycleCallback(pr *parser.ParseResult, c *parser.CallSite) bool {
	if (!strings.EqualFold(c.FuncName, "beforeEach") && !strings.EqualFold(c.FuncName, "afterEach")) || len(c.Chain) != 0 || pr == nil || !c.HasSpan || !pr.URI.IsFile() {
		return false
	}

	file := fileuri.Path(pr.URI)

	hook := strings.ToLower(c.FuncName)
	if !strings.EqualFold(filepath.Base(file), "BaseSpec.cfc") || !testBoxSystem(filepath.Dir(file)) || !strings.EqualFold(c.Caller, "run"+hook+"Closures") || argumentOf(pr, c.Caller, "suite") == nil || argumentOf(pr, hook, "body") == nil {
		return false
	}

	methods := r.sourceMethods(file)
	setter := methods[hook].body

	field := "this.$suitesReverseLookup[this.$suiteContext]." + hook + "="
	if strings.Count(setter, wheelsTokens(field)) != 1 || !strings.Contains(setter, wheelsTokens(field+"arguments.body;")) {
		return false
	}

	body := methods[strings.ToLower(c.Caller)].body
	if strings.Contains("\t"+body, "\t"+wheelsTokens("suite=")) || strings.Contains(body, wheelsTokens("."+hook+"=")) {
		return false
	}

	switch strings.ToLower(c.Variable) {
	case "arguments.suite":
		return strings.Count(body, wheelsTokens("arguments.suite."+hook+"(")) == 1
	case "item":
		return hook == "beforeeach" && suiteCallbackTree(body)
	case "parentsuite":
		return hook == "aftereach" && strings.Count(body, wheelsTokens("parentSuite=")) == 2 &&
			strings.Contains(body, wheelsTokens("var parentSuite=arguments.suite.parentRef;while(!isSimpleValue(parentSuite)){parentSuite.afterEach(")) &&
			strings.Contains(body, wheelsTokens("parentSuite=parentSuite.parentRef;")) && strings.Count(body, wheelsTokens("parentSuite.afterEach(")) == 1
	}

	return false
}

// The reverse execution list contains parent hooks and annotated methods.
// Account for all five uses (creation, two appends, sort and dispatch).
// An extra write or an escape to another function invalidates that proof.
func suiteCallbackTree(body string) bool {
	if strings.Count(body, wheelsTokens("reverseTree")) != 5 || strings.Count(body, wheelsTokens("item.beforeEach(")) != 1 {
		return false
	}

	for _, part := range []string{
		"var reverseTree=[];",
		"var parentSuite=arguments.suite.parentRef;while(!isSimpleValue(parentSuite)){arrayAppend(reverseTree,{beforeEach:parentSuite.beforeEach,beforeEachData:parentSuite.beforeEachData});parentSuite=parentSuite.parentRef;}",
		`arrayEach(getUtility().getAnnotatedMethods(annotation="beforeEach",metadata=getMetadata(this)),function(item){arrayAppend(reverseTree,{beforeEach:this[arguments.item.name],beforeEachData:{}});});`,
		"arraySort(reverseTree,function(a,b){return -1;});",
		"arrayEach(reverseTree,function(item){item.beforeEach(",
	} {
		_, tail, ok := strings.Cut(body, wheelsTokens(part))
		if !ok {
			return false
		}

		body = tail
	}

	return true
}

func testBoxSystem(dir string) bool {
	path := strings.ToLower(filepath.ToSlash(dir))

	return strings.HasSuffix(path, "/testbox/system") || strings.HasSuffix(path, "/wheels/wheelstest/system")
}

// TestBox and the Wheels distribution pass the bundle through thread.target
// and pass the BDD runner itself into runSpec. Look up the final method in
// that distribution's own files, including when both distributions exist.
func (r *Resolver) specRunnerTarget(pr *parser.ParseResult, c *parser.CallSite) string {
	thread := strings.EqualFold(c.Variable, "thread.target") && strings.EqualFold(c.Caller, "testSuite") && len(c.Chain) == 0

	runner := strings.EqualFold(c.Variable, "arguments.runner") && strings.EqualFold(c.Caller, "runSpec") && len(c.Chain) == 1 && strings.EqualFold(c.Chain[0], "$call:getTestBox()")
	if (!thread && !runner) || pr == nil || !pr.URI.IsFile() {
		return ""
	}

	file := fileuri.Path(pr.URI)

	dir := filepath.Dir(file)
	if thread {
		if !strings.EqualFold(filepath.Base(dir), "runners") || !testBoxSystem(filepath.Dir(dir)) || (!strings.EqualFold(filepath.Base(file), "BDDRunner.cfc") && !strings.EqualFold(filepath.Base(file), "UnitRunner.cfc")) {
			return ""
		}

		body := r.sourceMethods(file)["testsuite"].body
		if strings.Count(body, wheelsTokens("thread.target=")) != 1 || !strings.Contains(body, wheelsTokens("thread.target=arguments.target;")) {
			return ""
		}

		return filepath.Join(filepath.Dir(dir), "BaseSpec.cfc")
	}

	if !testBoxSystem(dir) || !strings.EqualFold(filepath.Base(file), "BaseSpec.cfc") || argumentOf(pr, c.Caller, "runner") == nil {
		return ""
	}

	methods := r.sourceMethods(filepath.Join(dir, "runners", "BDDRunner.cfc"))
	if !strings.Contains(methods["init"].body, wheelsTokens("variables.testbox=arguments.testbox;")) || !strings.Contains(methods["testsuite"].body, wheelsTokens("runner=this")) {
		return ""
	}

	return filepath.Join(dir, "TestBox.cfc")
}
