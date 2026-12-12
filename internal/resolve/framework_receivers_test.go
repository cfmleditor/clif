package resolve

import (
	"strings"
	"testing"
)

func TestOptionalCriteria(t *testing.T) {
	const src = `component extends="cborm.models.VirtualEntityService" {
 function search(any criteria){
 var q=(isNull(arguments.criteria)?newCriteria():arguments.criteria);
 q.isTrue("live").when(true,function(c){
 arguments.c.isEq("name","x");
 });
 }
 }`

	for _, tc := range []struct {
		from, to string
		known    bool
	}{
		{"", "", true},
		{"any criteria", "required any criteria", false},
		{"any criteria", "string criteria", false},
		{"newCriteria()", "other()", false},
		{"q.isTrue", "q=other;\n q.isTrue", false},
		{".isTrue(\"live\")", ".list()", false},
		{"arguments.c.isEq", "arguments.c=other; arguments.c.isEq", false},
	} {
		t.Run(tc.to, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{"Service.cfc": strings.Replace(src, tc.from, tc.to, 1)})

			got := reasonsIn(t, dir, "Service.cfc")
			if reason, ok := got["arguments.c.isEq"]; !ok || (reason == "") != tc.known {
				t.Errorf("callback: %v", got)
			}
		})
	}
}

func TestBinderMappingLoop(t *testing.T) {
	const binder = `component {
 function getMapping(name){return variables.mappings[arguments.name];}
 function map(name){
 variables.currentMapping=[];
 variables.mappings[name]=new coldbox.system.ioc.config.Mapping(name);
 arrayAppend(variables.currentMapping, variables.mappings[name]);
 }
 function visit(){
 for(var item in variables.currentMapping){
 item.work();
 item.typo();
 }
 }
 }`

	for _, tc := range []struct {
		from, to string
		known    bool
	}{
		{"", "", true},
		{"new coldbox.system.ioc.config.Mapping(name)", "runtime", false},
		{"function visit(){", "function visit(){variables.currentMapping=other;", false},
		{"function visit(){", "function visit(){arrayAppend(variables.currentMapping,other);", false},
	} {
		dir := t.TempDir()

		const file = "coldbox/system/ioc/config/Binder.cfc"
		writeFiles(t, dir, map[string]string{file: strings.Replace(binder, tc.from, tc.to, 1), "coldbox/system/ioc/config/Mapping.cfc": "component {function work(){}}"})

		got := reasonsIn(t, dir, file)
		if reason, ok := got["item.work"]; !ok || (reason == "") != tc.known || got["item.typo"] == "" {
			t.Errorf("loop %s: %v", tc.to, got)
		}
	}
}

func TestLucliConstructorDependency(t *testing.T) {
	const module = `component {
 function getService(name){
 switch(name){
 case "helpers":variables.services.helpers=new services.Helpers();break;
 case "destroy":variables.services.destroy=new services.Destroy(helpers=getService("helpers"));break;
 }
 return variables.services[name];
 }
 }`

	for _, tc := range []struct {
		from, to string
		known    bool
	}{
		{"", "", true},
		{"getService(\"helpers\")", "getService(key)", false},
		{"new services.Helpers()", "new services.Other()", false},
		{"return variables.services[name]", "return somethingElse", false},
	} {
		dir := t.TempDir()

		const file = "lucli/services/Destroy.cfc"
		writeFiles(t, dir, map[string]string{
			"lucli/Module.cfc":           strings.Replace(module, tc.from, tc.to, 1),
			"lucli/services/Helpers.cfc": "component {function work(){}}",
			file: `component {
 function init(required any helpers){
 variables.helpers=arguments.helpers;
 }
 function run(){
 variables.helpers.work();
 variables.helpers.typo();
 }
 }`,
		})

		got := reasonsIn(t, dir, file)
		if reason, ok := got["variables.helpers.work"]; !ok || (reason == "") != tc.known || got["variables.helpers.typo"] == "" {
			t.Errorf("dependency %s: %v", tc.to, got)
		}
	}
}

func TestCliBridgeContext(t *testing.T) {
	const (
		view = `<cfscript>
 migrator=application.wheels.migrator;
 local.bridge=$cliBridge();
 local.cliContext={host=this,migrator=migrator,datasource=data.datasource};
 local.bridge.dispatch(command=local.cliCommand,context=local.cliContext,params={});
 </cfscript>`
		file = "wheels/public/CliBridge.cfc"
	)

	for _, tc := range []struct {
		from, to string
		known    bool
	}{
		{"", "", true},
		{"migrator=migrator", "migrator=other", false},
		{"context=local.cliContext", "context=other", false},
		{"local.bridge=$cliBridge();", "local.bridge=other;", false},
		{"local.bridge=$cliBridge();", "local.bridge=$cliBridge();migrator=other;", false},
	} {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"wheels/public/views/cli.cfm": strings.Replace(view, tc.from, tc.to, 1),
			"wheels/Public.cfc":           `component {function $cliBridge(){return CreateObject("component","wheels.public.CliBridge").init();}}`,
			"wheels/Migrator.cfc":         `component {function migrateTo(){}}`,
			file: `component {
 function init(){variables.commandMap={"up"="up"};}
 function dispatch(command,context,params){
 local.method=variables.commandMap[arguments.command];
 return invoke(this,local.method,{context=arguments.context,params=arguments.params});
 }
 function up(required struct context){
 arguments.context.migrator.migrateTo();
 arguments.context.migrator.typo();
 }
 }`,
		})

		got := reasonsIn(t, dir, file)
		if reason, ok := got["arguments.context.migrator.migrateTo"]; !ok || (reason == "") != tc.known || got["arguments.context.migrator.typo"] == "" {
			t.Errorf("bridge %s: %v", tc.to, got)
		}
	}
}
