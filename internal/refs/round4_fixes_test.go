package refs

import (
	"path/filepath"
	"testing"
)

func TestRound4_MayStandAsValueCFReturn(t *testing.T) {
	t.Parallel()

	call, other := mayUse("<cffunction name=\"f\"><cfreturn helper></cffunction>", "helper")
	if call {
		t.Fatal("expected call=false for <cfreturn helper>")
	}

	if !other {
		t.Fatal("expected other=true for <cfreturn helper>")
	}
}

func TestRound4_RelativePathSkipsOutsideRoots(t *testing.T) {
	t.Parallel()

	rootA := filepath.Join(string(filepath.Separator), "workspace", "a", "very", "deep", "project", "root")
	otherFile := filepath.Join(string(filepath.Separator), "other", "x.cfc")

	got := relativePath(otherFile, []string{rootA})
	if got != otherFile {
		t.Fatalf("relativePath returned %q for file outside root, want original %q", got, otherFile)
	}
}

func TestRound4_CollectAssignedInScriptOnce(t *testing.T) {
	t.Parallel()

	src := `component {
		function f(a, b) {
			var x = 1;
			variables.y = 2;
			for (item in list) {}
			http url="x" result="res";
			obj.prop = 3;
		}
	}`

	out := map[string]bool{}
	collectAssignedInScript(src, out)

	for _, want := range []string{"a", "b", "x", "y", "item", "res"} {
		if !out[want] {
			t.Errorf("expected %q to be recorded as assigned", want)
		}
	}

	if out["prop"] {
		t.Error("obj.prop should not be recorded as assigned variable")
	}
}
