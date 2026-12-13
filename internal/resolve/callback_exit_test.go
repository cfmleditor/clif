package resolve

import "testing"

func TestCallbackExitGuard(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"Runner.cfc": `component {
function run(){
 if (!isObject(variables.hooks) || !structKeyExists(variables.hooks,"$finish")) {return;}
 var values=[];
 for(var k in data){arrayAppend(values,k);}
 variables.hooks.$finish(values);
}
function plain(){
 if(!structKeyExists(arguments.hooks,"finish")){return;}
 arguments.hooks.finish();
}
function bad(){
 if(!isObject(variables.hooks)&&!structKeyExists(variables.hooks,"maybe")){return;}
 variables.hooks.maybe();
}
function changed(){
 if(!structKeyExists(variables.hooks,"old")){return;}
 variables.hooks=other;
 variables.hooks.old();
}
function wrong(){
 if(!structKeyExists(variables.other,"other")){return;}
 variables.hooks.other();
}
function delayed(){
 if(!structKeyExists(variables.hooks,"later")){return;}
 var f=function(){variables.hooks.later();};
}
}`})
	got := reasonsIn(t, dir, "Runner.cfc")
	expectReasons(t, got, map[string]string{"variables.hooks.$finish": "", "arguments.hooks.finish": ""})

	for _, name := range []string{"maybe", "old", "other", "later"} {
		if got["variables.hooks."+name] == "" {
			t.Errorf("expected finding for %s: %+v", name, got)
		}
	}
}

func TestCallbackExitShadow(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"Runner.cfc": `component {
function structKeyExists(x,y){return true;}
function run(){
if(!structKeyExists(variables.hooks,"endTask")){return;}
variables.hooks.endTask();
}
}`})

	got := reasonsIn(t, dir, "Runner.cfc")
	if got["variables.hooks.endTask"] == "" {
		t.Fatal(got)
	}
}
