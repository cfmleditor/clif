package resolve

import (
	"strings"
	"testing"
)

func TestAOPBindings(t *testing.T) {
	const source = `component {
 variables._aop1_version="4";
 function _inject(key,value){variables[arguments.key]=arguments.value;}
 function augmentInterceptor(interceptor){
 arguments.interceptor.bean._inject=_inject;
 arguments.interceptor.bean._inject("getInterceptedMethods",_getInterceptedMethods);
 if(hasAroundMethod(arguments.interceptor)){augmentAroundInterceptor(arguments.interceptor);}
 }
 function _getInterceptedMethods(){}
 function augmentAroundInterceptor(interceptor){
 arguments.interceptor.bean._inject("proceed",_proceed);
 arguments.interceptor.bean._inject("preAround",_preAround);
 }
 function _preAround(){
 getInterceptedMethods();
 proceed();
 proceed();
 }
 function _proceed(){}
 function morphTargetBean(){
 variables.targetBean.$inject=_inject;
 variables.targetBean.$inject("$call",$call);
 }
 function $call(){}
 function runStacks(){variables.targetBean.$call();variables.targetBean.$typo();}
 function unrelated(){proceed();}
 }`

	for _, active := range []bool{true, false} {
		dir := t.TempDir()

		body := source
		if !active {
			body = strings.ReplaceAll(body, "._inject(", ".other(")
			body = strings.ReplaceAll(body, ".$inject(", ".other(")
		}

		writeFiles(t, dir, map[string]string{"framework/beanProxy.cfc": body})

		got := reasonsIn(t, dir, "framework/beanProxy.cfc")
		for _, key := range []string{"getInterceptedMethods", "variables.targetBean.$call"} {
			if v, ok := got[key]; !ok || (v == "") != active {
				t.Errorf("active=%v %s %v", active, key, got)
			}
		}

		for _, key := range []string{"proceed", "variables.targetBean.$typo", "proceed"} {
			if got[key] == "" {
				t.Errorf("unexpected %s binding %v", key, got)
			}
		}
	}
}
