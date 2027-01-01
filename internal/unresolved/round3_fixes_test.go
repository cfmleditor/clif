package unresolved

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

func TestMissingNamedMethodsReportsExtendsChainMiss(t *testing.T) {
	dir := t.TempDir()

	write := func(rel, content string) string {
		t.Helper()

		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		return p
	}

	base := write("Base.cfc", `component { function baseFn() {} }`)
	child := write("Child.cfc", `<cfcomponent extends="Base">
	<cffunction name="run">
		<cfinvoke method="doesNotExist">
	</cffunction>
</cfcomponent>`)

	rep := Scan(vfs.OS{}, []string{base, child}, []string{child}, &Options{})

	found := false

	for i := range rep.Calls {
		if rep.Calls[i].Function == "doesNotExist" {
			found = true

			break
		}
	}

	if !found {
		t.Fatalf("expected missing named method 'doesNotExist' in extends chain to be reported, got %+v", rep.Calls)
	}
}
