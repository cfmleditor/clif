package resolve

import (
	"strings"
	"testing"
)

func TestWireBoxRegistrationReturn(t *testing.T) {
	const (
		injector = `component {
 function registerNewInstance(required name, required instancePath) {
   lock name="registration" type="exclusive" timeout=20 {
     if (not variables.binder.mappingExists(arguments.name)) {
       var mapping = new coldbox.system.ioc.config.Mapping(arguments.name)
         .setType(variables.binder.TYPES.CFC)
         .setPath(arguments.instancePath);
       variables.binder.setMapping(arguments.name, mapping);
       return mapping;
     }
   }
   return variables.binder.getMapping(arguments.name);
 }
 }`
		mapping = `component accessors="true" {
 property name="type";
 property name="path";
 function start(){}
 }`
		binder = `component { Mapping function getMapping(required name){return variables.mappings[arguments.name];} }`
	)
	for _, tc := range []struct {
		name, owner, body, getter, model string
		known                            bool
	}{
		{"both branches", "coldbox.system.ioc.Injector", injector, binder, mapping, true},
		{"other receiver", "app.Injector", injector, binder, mapping, false},
		{"other return", "coldbox.system.ioc.Injector", strings.Replace(injector, "return mapping;", "return other;", 1), binder, mapping, false},
		{"competing branch", "coldbox.system.ioc.Injector", strings.Replace(injector, "lock name", "if(other){return other;} lock name", 1), binder, mapping, false},
		{"different binder result", "coldbox.system.ioc.Injector", injector, strings.Replace(binder, "Mapping function", "Other function", 1), mapping, false},
		{"different setter", "coldbox.system.ioc.Injector", injector, binder, strings.Replace(mapping, "function start", "function setPath(path){return 1;} function start", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{
				strings.ReplaceAll(tc.owner, ".", "/") + ".cfc": tc.body,
				"coldbox/system/ioc/config/Binder.cfc":          tc.getter,
				"coldbox/system/ioc/config/Mapping.cfc":         tc.model,
				"Caller.cfc": `component {function run(){
 var i=new ` + tc.owner + `();
 i.registerNewInstance("id","app.Service").start();
 i.registerNewInstance("id","app.Service").missing();
 }}`,
			})

			got := reasonsWith(t, &Resolver{}, dir, "Caller.cfc")
			if tc.known {
				expectReasons(t, got, map[string]string{"i.registerNewInstance.start": ""})

				if !strings.Contains(got["i.registerNewInstance.missing"], "method 'missing' not found in Mapping") {
					t.Fatal(got)
				}
			} else if !strings.Contains(got["i.registerNewInstance.start"], "no component return type") {
				t.Fatal(got)
			}
		})
	}
}
