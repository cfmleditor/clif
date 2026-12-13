package resolve

import "testing"

func TestResourceCriteriaBindings(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Resource.cfc": `component extends="cborm.models.resources.BaseHandler" {
 function load(){
 var criteria=variables.ormService.newCriteria();
 criteria.isEq("x",1);
 criteria.restrictions.like("y","z");
 criteria.typo();
 }
 function index(){
 arguments.criteria=variables.ormService.newCriteria().isEq("id",1);
 arguments.criteria.when(true,function(first){first.like("a","b");first.mispelled();})
 .when(true,function(second){second.restrictions.isEq("x",1);});
 arguments.criteria=other();
 arguments.criteria.when(true,function(changed){changed.isEq("x",1);});
 }
 function unrelated(){
 variables.other.newCriteria().when(true,function(wrong){wrong.isEq("x",1);});
 variables.ormService.newCriteria().list().when(true,function(rows){rows.isEq("x",1);});
 }
 }`,
		"Other.cfc": `component {function test(){
 var x=variables.ormService.newCriteria();
 x.isEq("x",1);
 }}`,
	})
	got := reasonsIn(t, dir, "Resource.cfc")
	expectReasons(t, got, map[string]string{"criteria.isEq": "", "criteria.restrictions.like": "", "first.like": "", "second.restrictions.isEq": ""})

	for _, k := range []string{"first.mispelled", "changed.isEq", "criteria.typo", "wrong.isEq", "rows.isEq"} {
		if got[k] == "" {
			t.Errorf("unexpected %s: %v", k, got)
		}
	}

	if got := reasonsIn(t, dir, "Other.cfc"); got["x.isEq"] == "" {
		t.Fatal(got)
	}
}
