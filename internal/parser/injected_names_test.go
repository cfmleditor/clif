package parser

import (
	"fmt"
	"strings"
	"testing"
)

func TestInjectedNames(t *testing.T) {
	const src = `/**
 * @users.inject id:UserService@api
 * @see the way to inject things
 */
component {
	property name="a" inject="A";
	property name="b" inject='provider:B@x';
	property name="c" inject;
	property name="d" inject="coldbox:setting:D" type="any";
	property name="e" inject="#dsl#";
	function init( required f inject="F" ) {
		getInstance( "G" ).x(); wirebox.getInstance( dsl="coldbox", name = "H" ); getInstance( "I" & suffix ); getInstance( name );
		map( "J" ).to( "models.J" ).into( x ); mapPath( "models.K" ); to( "nowhere" ); // getInstance( "L" )
		inject = "nothing"; x.inject( "nothing" );
	}
}`

	got := make([]string, 0, 12)

	for _, n := range InjectedNames(src) {
		if !n.Implied && !strings.HasPrefix(src[n.Start:], n.Name) {
			t.Errorf("%q is not at %d", n.Name, n.Start)
		}

		got = append(got, fmt.Sprintf("%s:%t:%t", n.Name, n.Path, n.Implied))
	}

	want := "UserService@api:false:false A:false:false B@x:false:false c:false:true F:false:false G:false:false H:false:false " +
		"models.J:true:false models.K:true:false nothing:false:false"
	if strings.Join(got, " ") != want {
		t.Errorf("got  %s\nwant %s", strings.Join(got, " "), want)
	}

	// In tags, and in a file being typed.
	tags := `<cfcomponent><cfproperty name="a" inject="A@x"><cfset b = getModel( "B" )><cfargument name="c" inject="model:C"></cfcomponent>`
	if n := InjectedNames(tags); len(n) != 3 || n[0].Name != "A@x" || n[1].Name != "B" || n[2].Name != "C" {
		t.Errorf("tags: %v", n)
	}

	for end := range len(src) {
		InjectedNames(src[:end])
	}
}
