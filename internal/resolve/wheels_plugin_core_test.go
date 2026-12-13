package resolve

import (
	"strings"
	"testing"
)

func TestWheelsPluginCore(t *testing.T) {
	const (
		plugin = `component {
 function linkTo(){
 return core.linkTo(argumentCollection=arguments);
 }
 function other(){
 core.redirectTo();
 }
 function missing(){
 core.missing();
 }
 }`
		loader = `component {
 function $defaultMixinTarget(){return "global";}
 function $initializeMixins(required struct variablesScope) {
 if(!structKeyExists(variablesScope,"core")){
 variablesScope.core={};
 structAppend(variablesScope.core,variablesScope);
 structDelete(variablesScope.core,"$wheels");
 }
 structAppend(variablesScope,application[local.appKey].mixins[local.className],true);
 }
 }`
	)

	for _, tc := range []struct {
		name, from, to string
		want           bool
	}{
		{"default", "", "", true},
		{"controller", "component {", "component mixin='controller' {", true},
		{"model", "component {", "component mixin='model' {", false},
		{"shadow", "function linkTo()", "function linkTo(required core)", false},
		{"rebound", "return core.", "var core=other; return core.", false},
		{"replaced member", "return core.", "core.linkTo=unknown; return core.", false},
		{"method target", "function linkTo(){", `function linkTo() mixin="model"{`, false},
		{"outside", "", "", false},
		{"manifest", "", "", false},
		{"loader", "", "", false},
		{"host", "", "", false},
		{"private", "function linkTo()", "private function linkTo()", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := controllerFiles()

			path := "plugins/Links/Links.cfc"
			if tc.name == "outside" {
				path = "services/Links/Links.cfc"
			}

			files[path] = strings.Replace(plugin, tc.from, tc.to, 1)
			if tc.name == "manifest" {
				files["plugins/Links/plugin.json"] = `{"mixins":"model"}`
			}

			files["wheels/Plugins.cfc"] = loader
			if tc.name == "loader" {
				files["wheels/Plugins.cfc"] = strings.Replace(loader, "structAppend(variablesScope.core,variablesScope);", "", 1)
			}

			if tc.name != "host" {
				files["wheels/Controller.cfc"] = strings.Replace(files["wheels/Controller.cfc"], "function init()", `function onDIcomplete(){$pluginObj().$initializeMixins(variables);} function init()`, 1)
			}

			dir := t.TempDir()
			writeFiles(t, dir, files)

			got := reasonsIn(t, dir, path)
			if why, ok := got["core.linkTo"]; !ok || (why == "") != tc.want || got["core.redirectTo"] == "" || got["core.missing"] == "" {
				t.Errorf("%v", got)
			}
		})
	}
}
