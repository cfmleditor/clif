package resolve

import "testing"

func TestInstalledCallbackOnTypedInstance(t *testing.T) {
	for _, tc := range []struct {
		name, assignment string
		want             bool
	}{
		{"direct", "obj.run=variables.worker;", true},
		{"shadowed", "variables.worker=1;obj.run=variables.worker;", false},
		{"scoped replacement", "obj.run=variables.worker;variables.obj=new Thing();", false},
		{"indexed replacement", `obj.run=variables.worker;obj["run"]=1;`, false},
		{"typo", "obj.run=variables.workre;", false},
		{"replaced", "obj.run=variables.worker;obj=new Thing();", false},
		{"overwritten", "obj.run=variables.worker;obj.run=1;", false},
		{"conditional", "if(ok) obj.run=variables.worker;", false},
		{"outside", "if(ok){obj.run=variables.worker;}", false},
		{"removed", `obj.run=variables.worker;structDelete(obj,"run");`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{"Thing.cfc": "component {}", "page.cfm": "<cfscript>\nfunction worker(){}\nobj=new Thing();\n" + tc.assignment + "\nobj.run();\nobj.typo();\n</cfscript>"})

			got := reasonsIn(t, dir, "page.cfm")
			if reason, ok := got["obj.run"]; !ok || (reason == "") != tc.want || got["obj.typo"] == "" {
				t.Fatal(got)
			}
		})
	}
}
