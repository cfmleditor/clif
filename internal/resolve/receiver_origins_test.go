package resolve

import "testing"

func TestSubcomponentMethodBoundaries(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Same.cfc": `component {function shared(){}} component name="Child" {function shared(){}}`,
		"Script.cfc": `component {function root(){}}
 component name="Child" {
 function childOnly(){}
 private function hidden(){}
 }
 component name="Sibling" {function siblingOnly(){}}`,
		"Tags.cfc": `<cfcomponent><cffunction name="outer"></cffunction></cfcomponent>
 <cfcomponent name="Child"><cffunction name="inner"></cffunction></cfcomponent>`,
		"Use.cfc": `component {function go(){
 var s=new Same$Child();s.shared();
 var a=new Script$child();
 a.childOnly();a.root();a.hidden();a.siblingOnly();
 var b=new Tags$Child();b.inner();b.outer();
 var c=new Script$missing();c.childOnly();
 }}`,
	})
	got := reasonsIn(t, dir, "Use.cfc")
	expectReasons(t, got, map[string]string{"a.childOnly": "", "b.inner": ""})

	for _, key := range []string{"s.shared", "a.root", "a.hidden", "a.siblingOnly", "b.outer", "c.childOnly"} {
		if got[key] == "" {
			t.Errorf("unexpected acceptance %s: %v", key, got)
		}
	}
}

func TestAssignedEmptyArrayChain(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"Use.cfc": `component {function run(){
 var result = [].append(provider.items(),true).map((item)=>item.getName());
 var invalid = [].append(1).missing();
 }}`})
	got := reasonsIn(t, dir, "Use.cfc")
	expectReasons(t, got, map[string]string{"append": "", "append.map": ""})

	if got["append.missing"] == "" || got["provider.items"] == "" {
		t.Errorf("lost member or argument checks: %v", got)
	}
}

func TestReturnedMethodAssignment(t *testing.T) {
	for _, tc := range []struct {
		name, setup, gap string
		want             bool
	}{
		{"direct", "result.read=variables.reader;", "", true},
		{"sibling", "result.read=variables.reader;result.write=variables.writer;", "", true},
		{"conditional", "if(ok){result.read=variables.reader;}", "", false},
		{"early return", "if(ok){return result;}result.read=variables.reader;", "", false},
		{"wrong method", "result.read=variables.typo;", "", false},
		{"reset", "result.read=variables.reader;result=new Item();", "", false},
		{"overwritten", "result.read=variables.reader;result.read=2;", "", false},
		{"changed", "result.read=variables.reader;", "x=new Item();", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{
				"Item.cfc":  "component {}",
				"Base.cfc":  `component {function reader(){} function writer(){} function make(){var result=new Item();` + tc.setup + `return result;}}`,
				"Child.cfc": `component extends="Base" {function run(){var x=make();` + tc.gap + `expect(x.read());}}`,
			})

			got := reasonsIn(t, dir, "Child.cfc")
			if reason, ok := got["x.read"]; !ok || (reason == "") != tc.want {
				t.Fatalf("%v", got)
			}
		})
	}
}

func TestReturnedMethodShadowedFactory(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Base.cfc":  `component {function reader(){} function make(){var result=new Item();result.read=variables.reader;return result;}}`,
		"Child.cfc": `component extends="Base" {function run(required function make){var x=make();x.read();}}`,
	})

	if got := reasonsIn(t, dir, "Child.cfc"); got["x.read"] == "" {
		t.Fatal(got)
	}
}
