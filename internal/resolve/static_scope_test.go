package resolve

import "testing"

func TestStaticScopeMethods(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Parent.cfc": `component {
 public static string function inherited(){return "yes";}
 private static function hidden(){}
 public static function overridden(){}
 }`,
		"Child.cfc": `component extends="Parent" {
 public static string function own(){return "yes";}
 private static function localHelper(){}
 public function ordinary(){}
 public function overridden(){}
 public function run(){
 static.own();
 STATIC.inherited();
 static.localHelper();
 static.hidden();
 static.ordinary();
 static.overridden();
 static.missing();
 }
 }`,
		"Shadow.cfc": `component extends="Parent" {
 function run(required static){
 static.inherited();
 }
 }`,
	})

	got := reasonsIn(t, dir, "Child.cfc")
	for key, want := range map[string]bool{"static.own": true, "STATIC.inherited": true, "static.localHelper": true, "static.hidden": false, "static.ordinary": false, "static.overridden": false, "static.missing": false} {
		if why, ok := got[key]; !ok || (why == "") != want {
			t.Errorf("%s: %v", key, got)
		}
	}

	if why, ok := reasonsIn(t, dir, "Shadow.cfc")["static.inherited"]; !ok || why == "" {
		t.Errorf("shadow: %q", why)
	}
}
