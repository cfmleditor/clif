package resolve

import "testing"

func TestTestBoxBoundSpecData(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Service.cfc": `component {function ping(){}}`,
		"Example.cfc": `component extends="testbox.system.BaseSpec" {
 function run(){
 var obj=new Service();
 it(title="scope",body=function(data){ arguments.data.$.ping(); },data={$=obj});
 it(title="test",body=function(data){
 arguments.data.item.ping();
 arguments.data.item.typo();
 arguments.data.missing.ping();
 },data={item=obj});
 it(title="other",body=function(data){
 arguments.data.changed=other();
 arguments.data.changed.ping();
 },data={changed=obj});
 unrelated(title="other",body=function(data){
 arguments.data.other.ping();
 },data={other=obj});
 }
 }`,
	})
	got := reasonsIn(t, dir, "Example.cfc")
	expectReasons(t, got, map[string]string{"arguments.data.item.ping": "", "arguments.data.$.ping": ""})

	for _, k := range []string{"arguments.data.item.typo", "arguments.data.missing.ping", "arguments.data.changed.ping", "arguments.data.other.ping"} {
		if got[k] == "" {
			t.Errorf("%s unexpectedly accepted: %v", k, got)
		}
	}
}
