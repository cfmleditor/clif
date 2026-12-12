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

	variable := strings.ToLower(c.Variable)
	if !strings.HasPrefix(variable, "arguments.") {
		return false
	}

	name := strings.TrimPrefix(variable, "arguments.")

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

	tokens := allTokens(pr.Content[provider.StartByte:closure.functionFrom])

	return len(tokens) == 2 && tokens[1].Kind == parser.TokLParen || len(tokens) == 4 && tokens[1].Kind == parser.TokLParen && strings.EqualFold(tokens[2].Value, "body") && (tokens[3].Value == "=" || tokens[3].Value == ":")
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
