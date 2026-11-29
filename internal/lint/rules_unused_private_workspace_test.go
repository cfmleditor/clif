package lint

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/vfs"
)

// TestUnusedPrivateMethodSeesOverridesAndMixins: a private method that
// overrides an ancestor's is a hook the ancestor calls, and one called from a
// template the component includes is used there. Neither is unused; a
// private method neither the file, an ancestor nor an include names still is.
func TestUnusedPrivateMethodSeesOverridesAndMixins(t *testing.T) {
	dir := t.TempDir()

	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		return p
	}

	write("Base.cfc", `<cfcomponent output="false">
	<cffunction name="run" access="public" output="false"><cfreturn hook()></cffunction>
	<cffunction name="hook" access="private" output="false"><cfreturn 1></cffunction>
</cfcomponent>`)
	child := write("Child.cfc", `<cfcomponent extends="Base" output="false">
	<cffunction name="hook" access="private" output="false"><cfreturn 2></cffunction>
	<cffunction name="orphan" access="private" output="false"><cfreturn 3></cffunction>
</cfcomponent>`)
	write("svc-extra.cfm", `<cffunction name="pub" access="public" output="false"><cfreturn helper()></cffunction>`)
	svc := write("Svc.cfc", `<cfcomponent output="false">
	<cffunction name="helper" access="private" output="false"><cfreturn 1></cffunction>
	<cffunction name="lonely" access="private" output="false"><cfreturn 1></cffunction>
	<cfinclude template="svc-extra.cfm">
</cfcomponent>`)
	write(".cflintrc", `{"inheritParent":false,"includes":[{"code":"UNUSED_PRIVATE_METHOD"}]}`)

	runner := NewNativeRunner(DefaultRegistry, "", "test")
	runner.SetResolver(&resolve.Resolver{FS: vfs.OS{}, Index: index.New(), WorkspaceFolders: []string{dir}})

	run, err := runner.Lint(context.Background(), []string{child, svc})
	if err != nil {
		t.Fatal(err)
	}

	var got []string

	for i := range run.Issues {
		for j := range run.Issues[i].Locations {
			got = append(got, run.Issues[i].Locations[j].Variable)
		}
	}

	slices.Sort(got)

	if want := []string{"lonely", "orphan"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
