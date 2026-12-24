package resolve

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/vfs"
)

// goReasons is why each call to go() in source does not resolve, "" for one
// that does. A has other(), B has go().
func goReasons(t *testing.T, source string) []string {
	t.Helper()

	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"A.cfc": `component { function other(){} }`,
		"B.cfc": `component { function go(){} }`,
	})

	r := &Resolver{FS: vfs.OS{}, Index: index.New(), WorkspaceFolders: []string{dir}}
	pr := parser.ParseWithOptions(cfpath.ToURI(filepath.Join(dir, "Page.cfc")), source, &parser.ParseOptions{ExtractCalls: true})

	var out []string

	calls := pr.AllCalls()
	for i := range calls {
		if calls[i].FuncName == "go" {
			out = append(out, r.CanResolveCall(&calls[i], pr, dir))
		}
	}

	return out
}

// TestATypeCheckReachesOnlyTheCallsItCovers: a call the check does not cover
// is on a value of unknown type, and was reported as missing from the type
// checked. The checks of "stillTyped" do cover it.
func TestATypeCheckReachesOnlyTheCallsItCovers(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		stillTyped bool
	}{
		{"unbraced in an if", `if ( c ) if ( !isInstanceOf( v, "A" ) ) return; v.go();`, false},
		{"unbraced in a for", `for ( var i = 1; i < 3; i++ ) if ( !isInstanceOf( v, "A" ) ) break; v.go();`, false},
		{"unbraced in a while", `while ( c() ) if ( !isInstanceOf( v, "A" ) ) return; v.go();`, false},
		{"after a call without a semicolon", "log( c )\nif ( !isInstanceOf( v, \"A\" ) ) return; v.go();", true},
		{"the exit is in an else if", "if ( !isInstanceOf( v, \"A\" ) ) { if ( c ) d = 1; else if ( d )\n return; } v.go();", false},
		{"the exit is in a nested if", "if ( !isInstanceOf( v, \"A\" ) ) { if ( c ) if ( d )\n return; } v.go();", false},
		{"exit after an unbraced if", `if ( !isInstanceOf( v, "A" ) ) { if ( c ) d = 1; else d = 2; return; } v.go();`, true},
		{"written later in the loop", `if ( !isInstanceOf( v, "A" ) ) return; while ( c() ) { v.go(); v = next(); }`, false},
		{"written later in a do loop", `if ( !isInstanceOf( v, "A" ) ) return; do { v.go(); v = next(); } while ( c() );`, false},
		{"written later in an outer loop", `if ( isInstanceOf( v, "A" ) ) { for ( var i in c ) { if ( i ) { v.go(); } arguments.v = next(); } }`, false},
		{"written after the loop", `if ( !isInstanceOf( v, "A" ) ) return; while ( c() ) { v.go(); } v = next();`, true},
		{"checked and written in one loop", `while ( c() ) { if ( !isInstanceOf( v, "A" ) ) continue; v.go(); v = next(); }`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := goReasons(t, `component { function run( v, c, d ){ `+tc.body+` } }`)
			if len(got) != 1 {
				t.Fatalf("read %d calls, want 1", len(got))
			}

			if typed := strings.Contains(got[0], "not found in A"); got[0] == "" || typed != tc.stillTyped {
				t.Errorf("reason %q, want it typed by the check: %v", got[0], tc.stillTyped)
			}
		})
	}

	got := goReasons(t, `<cfif not isInstanceOf( v, "A" )><cfreturn></cfif><cfloop condition="c()"><cfset v.go()><cfset v = next()></cfloop>`)
	if len(got) != 1 || got[0] == "" || strings.Contains(got[0], "not found in A") {
		t.Errorf("a tag loop that replaces the value: %q", got)
	}
}

// TestAValueThatPassedTwoChecksIsBothTypes: a call either type has is there.
func TestAValueThatPassedTwoChecksIsBothTypes(t *testing.T) {
	for _, body := range []string{
		`if ( !isInstanceOf( v, "A" ) || !isInstanceOf( v, "B" ) ) return; v.go(); v.other();`,
		`if ( !isInstanceOf( v, "B" ) ) return; if ( !isInstanceOf( v, "A" ) ) return; v.go();`,
		`if ( isInstanceOf( v, "B" ) ) { if ( isInstanceOf( v, "A" ) ) { v.go(); } }`,
		`if ( isInstanceOf( arguments.v, "B" ) && isInstanceOf( arguments.v, "A" ) ) { arguments.v.go(); }`,
	} {
		if got := goReasons(t, `component { function run( v ){ `+body+` } }`); len(got) != 1 || got[0] != "" {
			t.Errorf("%s: %q", body, got)
		}
	}
}

// TestACallbacksOwnNamesAreNotTheFunctionsAround: what a callback returns is
// typed by its own parameters and variables, not by variables of the same
// names in the function that calls map().
func TestACallbacksOwnNamesAreNotTheFunctionsAround(t *testing.T) {
	for _, tc := range []struct {
		name, callback string
		typed          bool
	}{
		{"arrow parameter", `( v ) => v`, false},
		{"function parameter", `function( v ){ return v; }`, false},
		{"parameter in a ternary", `function( v ){ return c ? new A() : v; }`, false},
		{"arguments", `function( x ){ return arguments.v; }`, false},
		{"unknown local", `function( x ){ var v = make( x ); return v; }`, false},
		{"unknown local scope", `function( x ){ local.v = make( x ); return local.v; }`, false},
		{"declared, not given a value", `function( x ){ var v; fill( v ); return v; }`, false},
		{"known local", `function( x ){ var o = new A(); return o; }`, true},
		{"the function's own", `function( x ){ return v; }`, true},
		{"constructed from a parameter", `( x ) => new A( x )`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := goReasons(t, "component { function run( list, c ){\nvar v = new A();\nvar m = list.map( "+tc.callback+" );\nm[ 1 ].go();\n} }")
			if len(got) != 1 {
				t.Fatalf("read %d calls, want 1", len(got))
			}

			if typed := strings.Contains(got[0], "not found in A"); got[0] == "" || typed != tc.typed {
				t.Errorf("reason %q, want it typed: %v", got[0], tc.typed)
			}
		})
	}
}

// TestManyTypeChecksAreReadOnce: each call read the code after every check
// before it again, so 2,000 checks in one function took over 40 seconds.
func TestManyTypeChecksAreReadOnce(t *testing.T) {
	const checks = 2000

	source := `component { function run( v ){` + strings.Repeat("\n"+`if ( !isInstanceOf( v, "B" ) ) return; v.go();`, checks) + "\n} }"
	done := make(chan []string, 1)

	go func() { done <- goReasons(t, source) }()

	select {
	case got := <-done:
		if len(got) != checks {
			t.Fatalf("read %d calls, want %d", len(got), checks)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("still reading after 20s")
	}
}

// TestAnElementsNameCanMeanSomethingElse: a callback's parameter is not the
// array of that name around it, and a loop variable given another value is no
// longer the loop's element.
func TestAnElementsNameCanMeanSomethingElse(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		typed      bool
	}{
		{"parameter named as the array", "list.each( function( a ){\na[ 1 ].go();\n} );", false},
		{"parameter of an outer callback", "list.each( function( a ){\nlist.each( function( x ){\na[ 1 ].go();\n} );\n} );", false},
		{"the array in a callback", "list.each( function( x ){\na[ 1 ].go();\n} );", true},
		{"loop variable replaced", "for ( var e in a ) {\ne = list.next();\ne.go();\n}", false},
		{"loop variable replaced in an if", "for ( var e in a ) {\nif ( list.ok() ) {\ne = list.next();\n}\ne.go();\n}", true},
		{"loop variable replaced after", "for ( var e in a ) {\ne.go();\ne = list.next();\n}", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := goReasons(t, "component { function run( list ){\nvar a = [ new A() ];\n"+tc.body+"\n} }")
			if len(got) != 1 {
				t.Fatalf("read %d calls, want 1", len(got))
			}

			if typed := strings.Contains(got[0], "not found in A"); got[0] == "" || typed != tc.typed {
				t.Errorf("reason %q, want it typed: %v", got[0], tc.typed)
			}
		})
	}
}
