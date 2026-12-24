package parser

import (
	"strings"
	"testing"
)

func TestComponentNames(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`component extends="a.Base" implements="I1, b.I2" { }`, "a.Base I1 b.I2"},
		{`component { function f() { return new a.B( new C() ); } }`, "a.B C"},
		{`component { x = createObject( "component", "a.B" ); y = createObject( "java", "java.util.Map" ); }`, "a.B"},
		{`component { if ( isInstanceOf( f( x, "no" ), "a.B" ) ) {} }`, "a.B"},
		// What a function returns and takes.
		{`component { a.B function f( required a.C c, D d = new E(), string s, x ) {} }`, "a.B a.C D E"},
		{`component { public static a.B[] function f( a.C[] c ) {} }`, "a.B a.C"},
		{`component { private function f( required, any type, B b hint="x, y" ) {} }`, "B"},
		{`component { v = function( a.B b ) {}; function g( x type="no" ) {} }`, "a.B"},
		{`component { x = user` + "\n" + `function f() {} }`, ""},
		{`component { any function f( struct s, Numeric n, query q ) {} }`, ""},
		// Properties, in either form.
		{`component { property a.B b; property name="c" type="a.C[]"; property name="d" inject="no"; property e; }`, "a.B a.C"},
		{`component { property name="a"` + "\n" + `property name="b" type="B"` + "\n" + ` }`, "B"},
		{`<cfcomponent><cfproperty name="p" type="a.P"><cffunction name="f" returntype="a.B" output="no"><cfargument name="type" type="C"><cfreturn new D()></cffunction></cfcomponent>`, "a.P a.B C D"},
		// Text, and names that only look like references.
		{`component { s = "new a.B()"; /* new a.C() */ x.extends = "a.D"; x.new( y ); }`, ""},
	} {
		names := ComponentNames(c.src)
		got := make([]string, 0, len(names))

		for _, n := range names {
			got = append(got, n.Name)

			if !strings.HasPrefix(c.src[n.Start:], n.Name) {
				t.Errorf("%s: %s is not at %d", c.src, n.Name, n.Start)
			}
		}

		if strings.Join(got, " ") != c.want {
			t.Errorf("%s\n got %q\nwant %q", c.src, strings.Join(got, " "), c.want)
		}
	}
}
