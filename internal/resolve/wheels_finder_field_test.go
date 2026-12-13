package resolve

import "testing"

func TestWheelsFinderFields(t *testing.T) {
	dir := t.TempDir()
	files := wheelsModelFiles()
	files["wheels/Model.cfc"] = `component {function findOne(){} function addError(){} function onMissingMethod(){}}`
	files["wheels/tests/_assets/models/Author.cfc"] = `component extends="wheels.Model" {function config(){hasOne("profile");hasMany("posts");}}`
	files["wheels/tests/_assets/models/Profile.cfc"] = `component extends="wheels.Model" {function profileOnly(){}}`
	files["wheels/tests/Spec.cfc"] = `component extends="wheels.WheelsTest" {
 function run(){
  g=application.wo;
  item.author=g.model("Author").findOne(include="profile");
  item.addError("first","required");
  item.author.addError("name","missing");
  item.author.profile.profileOnly();
  item.mut=g.model("Author").findOne(include="profile");
  item.mut.reset("name","missing");
  item.mut.profile.profileOnly();
  item.bad=g.model("Author").findOne(include="profile");
  item.bad.profile.typo();
  item.none=g.model("Author").findOne();
  item.none.profile.profileOnly();
  item.many=g.model("Author").findOne(include="posts");
  item.many.posts.addError();
  changed.old=g.model("Author").findOne();
  changed=other;
  changed.old.addError();
  badParent.wrong=other.model("Author").findOne();
  badParent.wrong.addError();
  parent.plain=model("Author").findOne();
  parent.plain.addError();
 }
}`
	writeFiles(t, dir, files)
	got := reasonsIn(t, dir, "wheels/tests/Spec.cfc")
	expectReasons(t, got, map[string]string{"item.author.addError": "", "item.author.profile.profileOnly": "", "parent.plain.addError": ""})

	for _, k := range []string{"item.mut.profile.profileOnly", "item.bad.profile.typo", "item.none.profile.profileOnly", "item.many.posts.addError", "changed.old.addError", "badParent.wrong.addError"} {
		if got[k] == "" {
			t.Errorf("%s lost diagnostic: %v", k, got)
		}
	}
}
