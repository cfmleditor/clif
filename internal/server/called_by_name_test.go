package server

import (
	"strings"
	"testing"

	"go.lsp.dev/protocol"
)

// A method named in a string is the one of the component it is called on,
// whatever else has its name: this file's function, a variable, another
// component's.
func TestAMethodNamedInAStringIsFollowed(t *testing.T) {
	const (
		script = "component {\nfunction ping( mine ) {}\nfunction g( o ) {\nvar svc = new Svc(); var ping = 1;\n@\n}\n}"
		tags   = "<cfcomponent>\n<cffunction name=\"ping\"></cffunction>\n<cffunction name=\"g\">\n<cfset var svc = new Svc()><cfset var ping = 1>\n@\n</cffunction>\n</cfcomponent>"
	)

	for call, page := range map[string]string{
		`invoke( svc, "|ping", o );`:                                      script,
		`invoke( "Svc", "|ping" );`:                                       script,
		`svc[ "|ping" ]( 1 );`:                                            script,
		`invoke component="Svc" method="|ping" a=1;`:                      script,
		`invoke method="|ping" component=svc returnvariable="x" { }`:      script,
		`invoke component="#svc#" method="|ping";`:                        script,
		`cfinvoke( component = "Svc", method = "|ping", a = f( 1, 2 ) );`: script,
		`cfinvoke( a = [ 1, 2 ], method = "|ping", component = svc );`:    script,
		`<cfinvoke component="Svc" method="|ping" a="1">`:                 tags,
		`<cfinvoke component="#svc#" method="|ping">`:                     tags,
		`<cfset svc[ "|ping" ]( 1 )>`:                                     tags,
	} {
		s, doc, at := calledWorkspace(t, [][2]string{
			{"Page.cfc", strings.Replace(page, "@", strings.Replace(call, "|", "", 1), 1)},
			{"Another.cfc", "component { function ping( other ) {} }"},
			{"Svc.cfc", "component {\n\n\n\n\n\n\nfunction ping( wanted ) {}\n}"},
		})
		s.References = true

		def, err := s.handleDefinition(t.Context(), at(call))
		if err != nil {
			t.Fatal(err)
		}

		loc, _ := def.(protocol.Location)
		if !strings.HasSuffix(string(loc.URI), "Svc.cfc") || loc.Range.Start.Line != 7 {
			t.Errorf("%s: defined at %v", call, def)
		}

		hover, err := s.handleHover(t.Context(), at(call))
		if err != nil {
			t.Fatal(err)
		}

		if h, _ := hover.(*protocol.Hover); h == nil || !strings.Contains(hoverText(h), "wanted") {
			t.Errorf("%s: hover %v", call, hover)
		}

		refs, err := s.handleReferences(t.Context(), at(call))
		if err != nil {
			t.Fatal(err)
		}

		if locs, _ := refs.([]protocol.Location); len(locs) != 1 || locs[0].URI != doc || locs[0].Range.Start.Line != 4 {
			t.Errorf("%s: used at %v", call, refs)
		}
	}
}

// A string that names no method being called is not one.
func TestAStringThatCallsNothing(t *testing.T) {
	for _, call := range []string{`log( "|ping" );`, `cfinvoke( component = "Svc", method = "|#ping#" );`} {
		s, _, at := calledWorkspace(t, [][2]string{
			{"Page.cfm", "<cfscript>\n" + strings.Replace(call, "|", "", 1) + "\n</cfscript>"},
			{"Svc.cfc", "component { function ping() {} }"},
		})

		hover, err := s.handleHover(t.Context(), at(call))
		if err != nil {
			t.Fatal(err)
		}

		if hover != nil {
			t.Errorf("%s: hover %v", call, hover)
		}
	}
}

// `this.save = function() {}` sets a variable and declares a method: its uses
// are the variable's in the file and the method's calls everywhere.
func TestReferencesToAMethodGivenAsAValue(t *testing.T) {
	for _, set := range []string{"this.save = function( a ) {};", "this.save = ( a ) => {};"} {
		s, _, at := calledWorkspace(t, [][2]string{
			{"Svc.cfc", "component {\n" + set + "\nfunction f() { this.save( 1 ); return this.save; }\n}"},
			{"Page.cfc", "component { function f() { var svc = new Svc(); svc.save( 1 ); } }"},
			{"Other.cfc", "component { function save() {} function f() { save(); } }"},
		})
		s.References = true

		refs, err := s.handleReferences(t.Context(), at("this.|save = "))
		if err != nil {
			t.Fatal(err)
		}

		if locs, _ := refs.([]protocol.Location); len(locs) != 3 {
			t.Errorf("%s: used at %v", set, refs)
		}
	}
}

// A rename left the method's name behind in a <cfinvoke> written in script,
// which then called nothing. It says so, as it does for `invoke( o, "save" )`.
func TestRenameOfAMethodInvokedInScript(t *testing.T) {
	for code, refused := range map[string]bool{
		`cfinvoke( component = "Svc", method = "ping" );`:          true,
		`invoke component="Svc" method="ping";`:                    true,
		`invoke method="ping" component="Svc" { }`:                 true,
		`cfhttp( url = "a", method = "ping" );`:                    false,
		`invoke component="Svc" method="a"; f( method = "ping" );`: false,
	} {
		_, err := renameAtMark(t, [][2]string{
			{"Svc.cfc", "component { function |ping() {} }"},
			{"Page.cfc", "component { function f() { " + code + " new Svc().ping(); } }"},
		})
		if (err != nil) != refused {
			t.Errorf("%s: %v", code, err)
		}
	}
}
