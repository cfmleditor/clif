package unresolved

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/vfs"
)

// A chain on super starts at the parent's method and goes on from what that
// returns; a method returning this returns the component that called it.
func TestAChainOnSuperIsFollowed(t *testing.T) {
	dir := t.TempDir()

	for name, src := range map[string]string{
		"Role.cfc": `component { function allows() {} }`,
		"Base.cfc": `component { Role function made() { return new Role(); } function init() { return this; } }`,
		"Page.cfc": `component extends="Base" { function own() {
	super.made().allows();
	super.init( 1 ).own();
	super.made()
		.allows();
	var r = super.made(); r.allows();
	var me = super.init(); me.own();
	super.made().no1();
	super.made().made();
	super.init().no2();
	super.gone().no3();
	r.no4();
} }`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	files := path.CollectCFML(vfs.OS{}, []string{dir})
	opt := &Options{WorkspaceFolders: []string{dir}}
	rep := ScanWithResolver(vfs.OS{}, NewResolver(vfs.OS{}, files, opt), files, files, opt)

	got := make([]string, 0, len(rep.Calls))
	for i := range rep.Calls {
		got = append(got, rep.Calls[i].Function)
	}

	if want := "no1 made no2 gone no3 no4"; strings.Join(got, " ") != want {
		t.Errorf("reported %q, want %q", strings.Join(got, " "), want)
	}
}
