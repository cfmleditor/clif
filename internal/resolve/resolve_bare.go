package resolve

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/nativetype"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
)

// resolveBareCall is canResolveCall for an unqualified call: this file, a
// function-reference local, the extends chain, cfinclude, and a
// variables-scope function reference.
func (r *Resolver) resolveBareCall(call *parser.CallSite, pr *parser.ParseResult, baseDir string, tr *callTrace) string {
	funcName := call.FuncName

	tr.addf("unqualified call to %q — checking same file", funcName)

	if r.bareCallInComponent(call, pr, baseDir, tr) || r.bareCallThroughContext(call, pr, baseDir, tr) {
		return ""
	}

	// A cf_name(...) script invocation is also recorded as a bare call.
	// Prefer normal function bindings, then use the same source and
	// mapping lookup as navigation. A missing template stays a finding.
	if call.HasSpan && pr.URI.IsFile() && len(funcName) > 3 && strings.EqualFold(funcName[:3], "cf_") {
		tags := pr.CustomTagCalls(nil)
		for i := range tags {
			tag := &tags[i]
			if tag.Script && tag.Kind == parser.CustomTagUnderscore && tag.Start == int(call.StartByte)+3 && strings.EqualFold(tag.Name, funcName[3:]) {
				if path := r.CustomTagTemplate(tag, fileuri.Path(pr.URI)); path != "" {
					tr.addf("%q invokes custom tag %s", funcName, path)
					tr.hit(TargetDynamic, path, nil)

					return ""
				}
			}
		}
	}

	if r.boxLangBranch(pr, call) {
		tr.hit(TargetBuiltin, "", nil)

		return ""
	}

	// Nor one the code checks the component has before calling it:
	// `if (StructKeyExists(variables, "config")) config();` is how Wheels
	// calls the config() a subclass may or may not declare, and TestBox-style
	// runners a spec's setup().
	for _, scope := range []string{"variables", "this"} {
		if guard := r.existsCheckGuarding(pr, scope, funcName, int(call.Line)); guard != "" {
			tr.addf("%q is called only %s — accepted as dynamic", funcName, guard)
			tr.hit(TargetDynamic, "", nil)

			return ""
		}
	}

	// Nor a function a Wheels plugin mixes into this kind of component: a
	// controller's, model's or test's bare call to `authenticateThis()`, which
	// the loader copies into the component when the request runs.
	if def := r.wheelsPluginMixinFunc(pr, funcName); def != nil {
		tr.hit(TargetExtends, "", def)
		tr.addf("found %q on a Wheels plugin that mixes it into this kind of component", funcName)

		return ""
	}

	// Nor a closure's parameter, checked only here, where the call would be
	// reported: a file's closures are read in full, and most bare calls
	// resolve before this.
	if call.Own == parser.OwnNone && call.HasSpan && r.closureDeclaresParameter(pr, int(call.StartByte), funcName) {
		tr.addf("%q is a parameter of a closure enclosing the call — treating as a call through a function-reference value, not a missing function", funcName)
		tr.hit(TargetDynamic, "", nil)

		return ""
	}

	if r.fileExtends(pr) != "" {
		if base, implied := r.fileMissingBase(pr, baseDir); base != "" {
			if implied {
				tr.addf("the framework base %s implies does not resolve (%s) — accepted as dynamic", r.fileExtends(pr), base)
				tr.hit(TargetDynamic, "", nil)

				return ""
			}

			return MissingBaseReason(base)
		}

		return "not found in extends chain"
	}

	return "no qualifier, not in file"
}

func sameFileFunction(pr *parser.ParseResult, funcName string) *parser.FunctionDef {
	return pr.FuncNamed(funcName)
}

// anyTakesArgument reports whether a function of the file called caller takes
// an argument called name.
func anyTakesArgument(pr *parser.ParseResult, caller, name string) bool {
	for f := range pr.FuncsNamed(caller) {
		if slices.ContainsFunc(f.Arguments, func(a parser.Argument) bool { return strings.EqualFold(a.Name, name) }) {
			return true
		}
	}

	return false
}

// bareCallInComponent reports whether an unqualified call is to a function the
// component has of its own or by inheritance, recording where it landed: this
// file, a function-reference local, the extends chain, the framework's virtual
// base, a WireBox delegate, or PresideSuperClass.
func (r *Resolver) bareCallInComponent(call *parser.CallSite, pr *parser.ParseResult, baseDir string, tr *callTrace) bool {
	funcName := call.FuncName

	scope := pr.FuncScopeAt(int(call.Line))

	// `rows.each( function( save ) { save(); } )` calls what it was passed,
	// whatever functions the component has. `this.save()` and `variables.save()` do not.
	if call.Own == parser.OwnNone && scope.Start != -1 && pr.CallsCallbackParameter(call, scope, funcName) {
		tr.addf("%q is an argument of the callback the call is in — treating as a call through a function-reference value", funcName)
		tr.hit(TargetDynamic, "", nil)

		return true
	}

	if def := sameFileFunction(pr, funcName); def != nil {
		tr.hit(TargetSameFile, "", def)
		tr.addf("found %q defined in this file", funcName)

		return true
	}

	// A bare call whose name matches a declared local variable or argument in
	// the enclosing function is a call through a function-reference value (e.g.
	// "var columnfn = ARGUMENTS.extend[x].column; ... columnfn(...)"), not a call
	// to a missing/undefined function — CFML supports first-class function
	// values assigned to locals/arguments. This is a genuinely different case
	// from "no qualifier, not in file": the identifier IS declared, its value is
	// just dynamic (unknown until runtime), so — same reasoning as the
	// ARGUMENTS.x-as-function-reference case below — there's nothing further to
	// verify statically, and it should not be reported as if it were a missing
	// function.
	if call.Own == parser.OwnNone && scope.Start != -1 {
		if pr.DeclaresFor(call, scope, funcName) {
			tr.addf("%q is a declared local variable/argument in the enclosing function — treating as a call through a function-reference value, not a missing function", funcName)
			tr.hit(TargetDynamic, "", nil)

			return true
		}
	}

	// A script function's parameters are not among the names the body walk
	// declares (FuncDeclares reads `var` locals and <cfargument> tags), so
	// `function apply( fn, v ) { return fn( v ); }` was reported as a call to a
	// function called fn. It is a call through the argument's value.
	if call.Own == parser.OwnNone && call.Caller != "" && anyTakesArgument(pr, call.Caller, funcName) {
		tr.addf("%q is an argument of the enclosing function %q — treating as a call through a function-reference value, not a missing function", funcName, call.Caller)
		tr.hit(TargetDynamic, "", nil)

		return true
	}

	// Check extends chain
	if r.fileExtends(pr) != "" {
		tr.addf("not in this file — checking extends chain (%s)", r.fileExtends(pr))

		if def := r.inheritedFunc(pr, funcName, baseDir); def != nil {
			tr.hit(TargetExtends, r.fileExtends(pr), def)
			tr.addf("found %q in extends chain", funcName)

			return true
		}
	}

	if def, base := r.virtualBaseFunc(pr, funcName); def != nil {
		tr.hit(TargetExtends, base, def)
		tr.addf("found %q on %s, which the framework gives this component by virtual inheritance", funcName, base)

		return true
	}

	if def := r.delegatedFunc(pr.Delegates, baseDir, funcName, 0); def != nil {
		tr.hit(TargetExtends, "", def)
		tr.addf("found %q among the methods a WireBox delegate gives this component", funcName)

		return true
	}

	if pr.URI.IsFile() && strings.HasPrefix(funcName, "$") {
		if def := r.presideSuperClassFunc(r.extendsChainOf(fileuri.Path(pr.URI)), funcName, 0); def != nil {
			tr.hit(TargetExtends, "", def)
			tr.addf("found %q on PresideSuperClass, which Preside's WireBox gives a presideService component", funcName)

			return true
		}
	}

	return false
}

// bareCallThroughContext reports whether an unqualified call is to a function
// the component reaches from outside itself, recording where it landed: a
// cfinclude, a Wheels host or include wrapper, a variables-scope function
// reference, a module helper, an onMissingMethod, or what every subclass
// declares.
func (r *Resolver) bareCallThroughContext(call *parser.CallSite, pr *parser.ParseResult, baseDir string, tr *callTrace) bool {
	if rawSSE(call, pr) {
		tr.hit(TargetBuiltin, "", nil)

		return true
	}

	funcName := call.FuncName

	if def, via := r.findThroughIncludes(pr, funcName); def != nil {
		tr.hit(TargetInclude, "", def)
		tr.addf("found %q through cfinclude, in %s", funcName, via)

		return true
	}

	if def := r.aopBinding(pr, call, tr); def != nil {
		tr.hit(TargetSameFile, "", def)

		return true
	}

	if def := r.wheelsMixinHostFunc(pr, funcName, call.Caller); def != nil {
		tr.hit(TargetExtends, "", def)
		tr.addf("found %q on the Wheels host that integrates this component's public methods", funcName)

		return true
	}

	if def := r.wheelsWrappedTemplateFunc(pr, funcName); def != nil {
		tr.hit(TargetInclude, "", def)
		tr.addf("found %q on the component that includes this template through a Wheels include wrapper", funcName)

		return true
	}

	// CFML looks a bare name up in the variables scope, so a bare call to
	// one the file assigns there — VARIABLES.render = ARGUMENTS.render —
	// is a call through that function-reference property, the same as the
	// qualified VARIABLES.render() accepted below. The parser records
	// VARIABLES.name() as a bare call wherever it reads it as a member of
	// this component, which is what left `#VARIABLES._renderTemplate()#`
	// in a string "no qualifier, not in file".
	if pr.HasScopedAssignment(parser.ScopeVariables, funcName) {
		tr.addf("%q is assigned in VARIABLES scope — a call through a function-reference property", funcName)
		tr.hit(TargetDynamic, "", nil)

		return true
	}

	// `this.done = arguments.done;` and then `this.done()`, the same.
	if call.OnThis() && pr.HasScopedAssignment(parser.ScopeThis, funcName) {
		tr.addf("%q is assigned in THIS scope — a call through a function-reference property", funcName)
		tr.hit(TargetDynamic, "", nil)

		return true
	}

	if def := r.coldBoxConfigEnv(pr, funcName, baseDir, call.Caller); def != nil {
		tr.hit(TargetComponent, fileuri.Path(def.URI), def)
		tr.addf("ColdBox injects %q from Env before configure", funcName)

		return true
	}

	if module, ok := r.moduleHelper(pr, funcName, baseDir); ok {
		tr.addf("%q is a helper the %s module mixes into ColdBox components", funcName, module)
		tr.hit(TargetDynamic, "", nil)

		return true
	}

	if r.thisCallAnswered(call, pr, baseDir) {
		tr.addf("%q is called through this., and the component answers a missing method with onMissingMethod", funcName)
		tr.hit(TargetDynamic, "", nil)

		return true
	}

	if comps := r.subclassesDeclare(pr, funcName, tr); comps != "" {
		tr.hit(TargetDynamic, comps, nil)

		return true
	}

	return false
}

// resolveBareChain is canResolveCall for a call chained onto a bare one,
// `expect( x ).toBe( 1 )`: the first call is looked up as a bare call is —
// this file, its extends chain, what it includes — and the rest of the chain
// is checked on what it returns.
//
// It was resolved as a bare call to the *last* name, which looked for toBe
// among the spec's own methods and reported it "not found in extends chain"
// — once the chain resolved, in every TestBox assertion.
func (r *Resolver) resolveBareChain(call *parser.CallSite, pr *parser.ParseResult, baseDir string, tr *callTrace) string {
	first := parser.CallHopName(call.Chain[0])

	// The hop carries its arguments when the parser read them. Recovering
	// them from the line instead finds nothing when the name is called
	// twice there.
	expression, ok := parser.CallExpression(call.Chain[0])
	if !ok {
		expression = factoryCallExpression(pr.Content, first, int(call.Line))
	}

	tr.addf("chained on a call to %q — looking it up as an unqualified call", first)

	return r.resolveChainFrom(r.bareFunc(first, pr, baseDir, call.Caller), first, expression, call, pr, baseDir, tr)
}

// resolveSuperChain is resolveBareChain for a chain that starts at a method of
// the parent: `super.init( x ).load()`. The method is the parent's, and one
// that returns this returns the component written here.
func (r *Resolver) resolveSuperChain(call *parser.CallSite, pr *parser.ParseResult, baseDir string, tr *callTrace) string {
	first := parser.CallHopName(call.Chain[0])

	tr.addf("chained on a call to super.%s", first)

	base := r.fileExtends(pr)
	if base == "" {
		return r.resolveSuperCall(first, pr, baseDir, tr)
	}

	def := r.ResolveFunc(base, first, baseDir)
	if def == nil {
		if missing, _ := r.fileMissingBase(pr, baseDir); missing != "" {
			return r.resolveSuperCall(first, pr, baseDir, tr)
		}

		return "chained on '" + first + "', which is not found (calling '" + call.FuncName + "')"
	}

	expression, _ := parser.CallExpression(call.Chain[0])

	rest := *call
	rest.Variable = ""

	return r.resolveChainFrom(def, first, expression, &rest, pr, baseDir, tr)
}

// resolveChainFrom follows call from its chain's first hop, first, which calls
// def on this component; nil when nothing declares it.
func (r *Resolver) resolveChainFrom(def *parser.FunctionDef, first, expression string, call *parser.CallSite, pr *parser.ParseResult, baseDir string, tr *callTrace) string {
	if def == nil && call.OnThis() && pr.URI.IsFile() {
		if e := r.slatwallGatewayReturn(fileuri.Path(pr.URI), call.Chain[0], baseDir); e != "" {
			tr.addf("this.%s() is answered by Slatwall's BaseService onMissingMethod, which returns %q", first, e)

			rest := *call
			rest.Own = parser.OwnNone
			rest.Chain = call.Chain[1:]
			rest.Component = e

			return r.canResolveCall(&rest, pr, baseDir, tr)
		}
	}

	if def == nil {
		if answer, ok := r.unboundChainHop(first, expression, call, pr, baseDir, tr); ok {
			return answer
		}

		if call.OnThis() {
			if ret, ok := nativetype.Method(nativetype.Type("struct"), first); ok && ret != "" {
				tr.addf("this.%s() is a struct member method on this, returning %q", first, ret)

				rest := *call
				rest.Own = parser.OwnNone
				rest.Chain = call.Chain[1:]
				rest.Component = ret

				return r.canResolveCall(&rest, pr, baseDir, tr)
			}
		}

		return "chained on '" + first + "', which is not found (calling '" + call.FuncName + "')"
	}

	ret, noFollow, soft := r.chainHopReturn("this component", first, "", def, tr)

	// A method returning the class declaring it, called on this subclass,
	// returns the subclass: as hopReturn does for a qualified call.
	if sub := r.selfTyped(fileuri.Path(pr.URI), baseDir, def, ret); sub != "" {
		ret = sub
	}

	if ret == "" && expression != "" {
		ret = r.expressionReturn(def, expression, baseDir, fileuri.Path(pr.URI))
	}

	if ret == "" {
		if e := r.receiverReturn(cfpath.FromURI(string(pr.URI)), first); e != "" {
			tr.addf("%q on this component returns what it binds it to: %q", first, e)
			ret = e
		}
	}

	if noFollow && ret != "" {
		tr.hit(TargetDynamic, ret, nil)

		return ""
	}

	// A dynamicIfMissing resolver's answer that names no file is dynamic here
	// as on every other path; recursing lost the flag, and the next hop
	// reported the component as one that does not exist.
	if soft && ret != "" && !r.componentExists(ret, baseDir) {
		tr.addf("%q names no file and came from a dynamicIfMissing resolver — the rest of the chain is dynamic", ret)
		tr.hit(TargetDynamic, ret, nil)

		return ""
	}

	if ret == "" {
		if reason, done := r.closureStructHops(def, fileuri.Path(pr.URI), first, call, 0, tr); done {
			return reason
		}

		ret = r.initArgGetter(def)
		if ret != "" {
			tr.addf("%q returns the property init stores from its argument, which every construction passes as %q", first, ret)
		}
	}

	if ret == "" {
		if r.engineValueReturn(def, fileuri.Path(pr.URI)) {
			tr.addf("%q returns what a built-in function hands back — the rest of the chain is dynamic", first)
			tr.hit(TargetDynamic, "", nil)

			return ""
		}

		return "method '" + first + "' has no component return type (chain to '" + call.FuncName + "')"
	}

	rest := *call
	rest.Chain = call.Chain[1:]
	rest.Component = ret

	return r.canResolveCall(&rest, pr, baseDir, tr)
}

// bareFunc finds what an unqualified call to name reaches: this file's own
// function, one its extends chain declares, or one a file it includes or is
// included by declares.
func (r *Resolver) bareFunc(name string, pr *parser.ParseResult, baseDir string, caller ...string) *parser.FunctionDef {
	if def := pr.FuncNamed(name); def != nil {
		return def
	}

	if r.fileExtends(pr) != "" {
		if def := r.inheritedFunc(pr, name, baseDir); def != nil {
			return def
		}
	}

	// The same order a call standing alone is looked up in (canResolveCall):
	// a chain headed by $getPresideObject() or a handler's getModel() found
	// nothing where the call alone resolved.
	if def, _ := r.virtualBaseFunc(pr, name); def != nil {
		return def
	}

	if def := r.delegatedFunc(pr.Delegates, baseDir, name, 0); def != nil {
		return def
	}

	if pr.URI.IsFile() && strings.HasPrefix(name, "$") {
		if def := r.presideSuperClassFunc(r.extendsChainOf(fileuri.Path(pr.URI)), name, 0); def != nil {
			return def
		}
	}

	if def, _ := r.findThroughIncludes(pr, name); def != nil {
		return def
	}

	if def := r.wheelsMixinHostFunc(pr, name, caller...); def != nil {
		return def
	}

	if def := r.coldBoxConfigEnv(pr, name, baseDir, caller...); def != nil {
		return def
	}

	return r.wheelsWrappedTemplateFunc(pr, name)
}

// resolveThisCall is canResolveCall for `this.name()`.
func (r *Resolver) resolveThisCall(funcName string, pr *parser.ParseResult, baseDir string, tr *callTrace) string {
	tr.addf("'this' qualifier — checking same file")

	for i := range pr.Funcs {
		if strings.EqualFold(pr.Funcs[i].Name, funcName) {
			tr.hit(TargetSameFile, "", &pr.Funcs[i])

			return ""
		}
	}

	if r.fileExtends(pr) != "" {
		tr.addf("not in this file — checking extends chain (%s)", r.fileExtends(pr))

		if def := r.inheritedFunc(pr, funcName, baseDir); def != nil {
			tr.hit(TargetExtends, r.fileExtends(pr), def)

			return ""
		}
	}

	if def := r.delegatedFunc(pr.Delegates, baseDir, funcName, 0); def != nil {
		tr.hit(TargetExtends, "", def)
		tr.addf("found %q among the methods a WireBox delegate gives this component", funcName)

		return ""
	}

	if def, via := r.findThroughIncludes(pr, funcName); def != nil {
		tr.hit(TargetInclude, "", def)
		tr.addf("found %q through cfinclude, in %s", funcName, via)

		return ""
	}

	if comps := r.subclassesDeclare(pr, funcName, tr); comps != "" {
		tr.hit(TargetDynamic, comps, nil)

		return ""
	}

	if r.fileExtends(pr) != "" {
		if base, implied := r.fileMissingBase(pr, baseDir); base != "" {
			if implied {
				tr.addf("the framework base %s implies does not resolve (%s) — accepted as dynamic", r.fileExtends(pr), base)
				tr.hit(TargetDynamic, "", nil)

				return ""
			}

			return MissingBaseReason(base)
		}
	}

	return "method '" + funcName + "' not found in current component"
}

// resolveSuperCall is canResolveCall for `super.name()`.
func (r *Resolver) resolveSuperCall(funcName string, pr *parser.ParseResult, baseDir string, tr *callTrace) string {
	if r.fileExtends(pr) == "" {
		return "super used but no extends"
	}

	tr.addf("'super' qualifier — checking extends chain (%s)", r.fileExtends(pr))

	if def := r.ResolveFunc(r.fileExtends(pr), funcName, baseDir); def != nil {
		tr.hit(TargetExtends, r.fileExtends(pr), def)

		return ""
	}

	if base, implied := r.fileMissingBase(pr, baseDir); base != "" {
		if implied {
			tr.addf("the framework base %s implies does not resolve (%s) — accepted as dynamic", r.fileExtends(pr), base)
			tr.hit(TargetDynamic, "", nil)

			return ""
		}

		return MissingBaseReason(base)
	}

	return "not found in parent component"
}
