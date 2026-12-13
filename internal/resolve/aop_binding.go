package resolve

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
)

// AOP/1 transplants proxy functions into the target and interceptor scopes.
// Only follow an alias if its installer passes that exact function reference.
func (r *Resolver) aopBinding(pr *parser.ParseResult, c *parser.CallSite, tr *callTrace) *parser.FunctionDef {
	if pr == nil || len(c.Chain) != 0 || !strings.EqualFold(filepath.Base(fileuri.Path(pr.URI)), "beanProxy.cfc") || !mentions(pr.Content, "_aop1_version") {
		return nil
	}

	file := fileuri.Path(pr.URI)

	src := r.sourceInfo(file)
	if src.content != pr.Content {
		return nil
	}

	methods := src.methodMap()

	has := func(method, s string) bool { return strings.Contains(methods[method].body, wheelsTokens(s)) }
	if !has("_inject", "variables[arguments.key]=arguments.value;") {
		return nil
	}

	name, caller := strings.ToLower(c.FuncName), strings.ToLower(c.Caller)
	receiver := strings.ToLower(c.Variable)

	const (
		augment = "augmentinterceptor"
		around  = "augmentaroundinterceptor"
		bean    = "arguments.interceptor.bean."
	)

	installed := func(method, alias string) bool {
		if method == around && !has(augment, "augmentAroundInterceptor(arguments.interceptor);") {
			return false
		}

		return has(augment, bean+"_inject=_inject;") && has(method, bean+`_inject("`+alias+`",_`+alias+`);`)
	}

	var target string

	switch receiver {
	case "variables.targetbean", "arguments.targetbean":
		direct := receiver == "variables.targetbean" && (caller == "runstacks" || caller == "runaroundstack")

		forwarded := receiver == "arguments.targetbean" && caller == "_proceed" && installed(around, "proceed")
		if name == "$call" && (direct || forwarded) && has("morphtargetbean", "variables.targetBean.$inject=_inject;") && has("morphtargetbean", `variables.targetBean.$inject("$call",$call);`) {
			target = name
		}
	case "arguments.interceptor.bean":
		if caller == around && name == "_inject" && has(augment, bean+"_inject=_inject;") && has(augment, "augmentAroundInterceptor(arguments.interceptor);") {
			target = name
		}

		if caller == "addinterceptor" && name == "addinterceptedmethods" && has(caller, "augmentInterceptor(arguments.interceptor);") && installed(augment, name) {
			target = "_" + name
		}
	case "":
		if caller == "_prearound" && installed(around, "prearound") && (name == "getinterceptedmethods" && installed(augment, name) || name == "proceed" && installed(around, name)) {
			target = "_" + name
		}

		if caller == "_proceed" && installed(around, "proceed") && name == "islast" && installed(around, name) {
			target = "_" + name
		}
	case "variables.nextinterceptor", "variables.aroundinterceptors[].bean":
		next := receiver == "variables.nextinterceptor" && caller == "_proceed" && has(around, `prevInterceptor.bean._inject("nextInterceptor",arguments.interceptor.bean,"private");`)

		first := receiver == "variables.aroundinterceptors[].bean" && caller == "runaroundstack" && has("addinterceptor", "arrayAppend(variables.aroundInterceptors,arguments.interceptor);")
		if name == "prearound" && installed(around, name) && (next || first) {
			target = "_" + name
		}
	}

	if target == "" {
		return nil
	}

	for i := range pr.Funcs {
		if strings.EqualFold(pr.Funcs[i].Name, target) {
			tr.addf("AOP/1 installs %q as %q", target, name)

			return &pr.Funcs[i]
		}
	}

	return nil
}
