package resolve

import "testing"

func TestWheelsRuntimeModelMembers(t *testing.T) {
	dir := t.TempDir()
	files := wheelsModelFiles()
	files["wheels/Model.cfc"] = `component {
 function primaryKey(){}
 function save(){}
 function errorsOn(){}
 function onMissingMethod(){}
 }`
	files["wheels/model/Example.cfc"] = `component {
 function resolve(){
 local.m=model(arguments.association.modelName);
 local.m.primaryKey();
 local.m.unknownMethod();
 local.m=other();
 local.m.save();
 }
 }`
	files["wheels/model/create.cfc"] = `component {
 function $createInstance(){
 local.rv=$createObjectFromRoot(path=p,fileName=f,method="$initModelObject");
 local.rv.save();
 local.other=$createObjectFromRoot(path=p,fileName=f,method="init");
 local.other.save();
 }
 }`
	files["wheels/Seeder.cfc"] = `component {
 function seed(){
 var modelInstance=model(modelName);
 var row=modelInstance.new(record);
 row.save();
 row.bad();
 }
 }`
	files["wheels/view/miscellaneous.cfc"] = `component {
 function $getObject(objectName){
 local.rv=variableScope[arguments.objectName];
 return local.rv;
 }
 }`
	files["wheels/view/errors.cfc"] = `component {
 function show(){
 local.item=$getObject(arguments.objectName);
 local.item.errorsOn();
 local.item.noSuch();
 }
 }`
	files["Example.cfc"] = files["wheels/model/Example.cfc"]
	writeFiles(t, dir, files)

	for _, tc := range []struct{ file, ok, bad string }{
		{"wheels/model/Example.cfc", "local.m.primaryKey", "local.m.unknownMethod"},
		{"wheels/model/create.cfc", "local.rv.save", "local.other.save"},
		{"wheels/Seeder.cfc", "row.save", "row.bad"},
		{"wheels/view/errors.cfc", "local.item.errorsOn", "local.item.noSuch"},
	} {
		got := reasonsIn(t, dir, tc.file)
		expectReasons(t, got, map[string]string{tc.ok: ""})

		if got[tc.bad] == "" || tc.file == "wheels/model/Example.cfc" && got["local.m.save"] == "" {
			t.Error(got)
		}
	}

	if got := reasonsIn(t, dir, "Example.cfc"); got["local.m.primaryKey"] == "" {
		t.Fatal(got)
	}
}
