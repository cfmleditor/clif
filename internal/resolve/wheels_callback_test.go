package resolve

import (
	"strings"
	"testing"
)

func TestMapperCallbackReceiver(t *testing.T) {
	for _, tc := range []struct {
		name, invocation, chain string
		known                   bool
	}{
		{"forwarded", "arguments.callback(this);", "$draw().", true},
		{"direct", "arguments.callback(this);", "", true},
		{"unrelated", "arguments.callback(other);", "$draw().", false},
		{"conflict", "arguments.callback(this);arguments.callback(other);", "$draw().", false},
		{"broken chain", "arguments.callback(this);", "missing().", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := mapperFiles()
			files["wheels/mapper/resources.cfc"] = `component {
 public struct function resource(any callback){` + tc.invocation + `return this;}
 public struct function resources(any callback){return resource(argumentCollection=arguments,$plural=true,$call="resources");}
 }`
			files["Page.cfc"] = `component {function run(){
 var m=new wheels.Mapper();
 m.` + tc.chain + `resources(name="posts",callback=function(child){
 child.route("/");
 child.misspelled();
 });
 }}`
			dir := t.TempDir()
			writeFiles(t, dir, files)

			got := reasonsIn(t, dir, "Page.cfc")
			if tc.known {
				if got["child.route"] != "" || !strings.Contains(got["child.misspelled"], "not found in") {
					t.Errorf("callback: %v", got)
				}
			} else if got["child.route"] == "" {
				t.Errorf("unexpected mapper: %v", got)
			}
		})
	}
}
