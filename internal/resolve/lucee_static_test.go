package resolve

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLuceeStaticRuntime(t *testing.T) {
	dir := t.TempDir()

	const src = `<cfscript>
var x=lucee.runtime.op.Caster::cfTypeToClass(x,y);
var x=lucee.runtime.op.Caster::cfTypeToClasses(x,y);
var c=new lucee.runtime.op.Caster();
c.cfTypeToClass(x,y);
</cfscript>`
	if err := os.WriteFile(filepath.Join(dir, "test.cfm"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, e := range []string{"lucee", "adobe"} {
		got := reasonsWith(t, &Resolver{NativeEngine: e}, dir, "test.cfm")
		if len(got) != 3 || (got["cfTypeToClass"] == "") != (e == "lucee") || got["cfTypeToClasses"] == "" || got["c.cfTypeToClass"] == "" {
			t.Errorf("%s %+v", e, got)
		}
	}
}
