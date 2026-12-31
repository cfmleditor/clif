package refs

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

// A function passed on, or called by a key, is used. A variable or a key that
// has its name is not the function.
func TestFindReadsFunctionsPassedOn(t *testing.T) {
	const svc = "component {\n\tfunction save() {}\n}\n"

	for src, want := range map[string]int{
		"var a = new A(); arrayEach( [], a.save );":              1,
		"var a = new A(); var f = a.save;":                       1,
		"var a = new A(); return a.save;":                        1,
		"var a = new A(); a[ \"save\" ]( 1 ); a['save']();":      2,
		"var a = new A(); ( new A() ).save(); (a).save;":         1,
		"var o = { save : 1 }; writeOutput( o.save );":           0,
		"var a = new A(); if ( a.save > 1 ) { x = a.save & 1; }": 0,
		"var a = new A(); var k = a[ \"save\" ];":                0,
	} {
		dir := t.TempDir()
		write(t, dir, map[string]string{"A.cfc": svc, "Use.cfc": "component {\n\tfunction run( b ) {\n" + src + "\n\t}\n}\n"})

		resolved := 0

		for _, e := range Find(vfs.OS{}, []string{dir}, &Options{FuncName: "save", SourceFile: filepath.Join(dir, "A.cfc"), Resolver: testResolver(dir)}) {
			if e.Resolved {
				resolved++
			}
		}

		if resolved != want {
			t.Errorf("%s: %d uses, want %d", src, resolved, want)
		}
	}
}

func TestFindReadsTheComponentsOwnFunctionPassedOn(t *testing.T) {
	const head = "component {\n\tfunction save() {}\n\tfunction run( rows ) {\n"

	var got []string

	for i, src := range []string{
		"arrayMap( rows, save );",
		"arrayMap( rows, variables.save );",
		"var f = this.save;",
		"return save;",
		"var save = 1; arrayMap( rows, save );",
		"variables.save = 1; writeOutput( variables.save );",
		"for ( save in rows ) { writeOutput( save ); }",
		"loop array=rows item=\"local.save\" { writeOutput( save ); }",
		"rows.each( function( x, save ) { writeOutput( save ); } );",
		"rows.each( ( save ) => writeOutput( save ) );",
		"rows.each( save => writeOutput( save ) );",
		"writeOutput( rows.save );",
		"var f = save\n\t\tf( 1 )",
		"var f = rows ? save : 1;",
		"var f = rows ? 1 : save;",
		"var f = save ?: 1;",
		"return save // it",
		"var f = save\n\t\t\t& 1",
		"var f = { a: 1, save: 2 };",
		"var action = \"save\"; action = \"save\"; arrayMap( rows, save );",
		"rows.save = save;",
		"request.rows.save = save;",
		"request.save = 1; return save;",
	} {
		dir := t.TempDir()
		write(t, dir, map[string]string{"A.cfc": head + src + "\n\t}\n}\n"})

		if n := len(Find(vfs.OS{}, []string{dir}, &Options{FuncName: "save", SourceFile: filepath.Join(dir, "A.cfc"), Resolver: testResolver(dir)})); n > 0 {
			got = append(got, fmt.Sprint(i, ":", n))
		}
	}

	if want := []string{"0:1", "1:1", "2:1", "3:1", "12:1", "13:1", "14:1", "15:1", "16:1", "19:1", "20:1", "21:1"}; !slices.Equal(got, want) {
		t.Errorf("found %s, want %s", strings.Join(got, " "), strings.Join(want, " "))
	}
}

func write(t *testing.T, dir string, files map[string]string) {
	t.Helper()

	for name, src := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
