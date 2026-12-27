package refs

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

// A component is found however a file names it, and wherever: only what a
// variable of the component's was assigned, written as it was searched for,
// used to be.
func TestFindComponentRefsFindsEveryNameOfIt(t *testing.T) {
	dir := t.TempDir()

	for name, src := range map[string]string{
		"models/User.cfc": `component {}`,
		"other/User.cfc":  `component { x = new User(); }`,
		"models/Kin.cfc":  `component extends="User" {}`,
		"Page.cfc": `component {
	function f( required models.User u ) {
		var local1 = new models.User();
		new models.User().save();
		return createObject( "component", "models.User" );
	}
}`,
	} {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	entries, _ := FindComponentRefs(vfs.OS{}, []string{dir}, "models.User", testResolver(dir))

	got := make([]string, 0, len(entries))
	for i := range entries {
		got = append(got, fmt.Sprintf("%s:%d %s", filepath.Base(entries[i].File), entries[i].Line+1, entries[i].Variable))
	}

	slices.Sort(got)

	if want := []string{"Kin.cfc:1 ", "Page.cfc:2 u", "Page.cfc:3 local1", "Page.cfc:4 ", "Page.cfc:5 "}; !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

// A component at the root has no dot in its name, and was searched for as a
// function.
func TestFindTargetFindsAComponentWithNoDot(t *testing.T) {
	dir := t.TempDir()

	for name, src := range map[string]string{
		"IBase.cfc":  `interface {}`,
		"Two.cfc":    `interface extends="IOther, IBase" {}`,
		"Bare.cfc":   `component implements=IBase {}`,
		"IOther.cfc": `interface {}`,
		"save.cfc":   `component {}`,
		"Page.cfc":   `component { function save() {} function f() { save(); x = new save(); } }`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	r := testResolver(dir)

	for target, want := range map[string]int{"ibase": 2, "save": 1, "nosuch": 0} {
		if entries, _ := FindTarget(vfs.OS{}, []string{dir}, target, r, nil); len(entries) != want {
			t.Errorf("%s: %+v, want %d", target, entries, want)
		}
	}
}
