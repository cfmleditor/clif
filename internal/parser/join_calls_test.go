package parser

import (
	"strings"
	"testing"
)

func TestJoinCalls(t *testing.T) {
	for in, want := range map[string]string{
		`f( 1 )`:                          `f( 1 )`,
		`f ( 1 )`:                         `f( 1 )`,
		"a.f\n\t( 1 ).g  ( h ( 2 ) )":     `a.f( 1 ).g( h( 2 ) )`,
		`f ( "g ( 1 )", 'it ( x )' )`:     `f( "g ( 1 )", 'it ( x )' )`,
		`a and ( b ) or not ( c )`:        `a and ( b ) or not ( c )`,
		`svc.is ( 1 )`:                    `svc.is( 1 )`,
		`1 ( 2 )`:                         `1 ( 2 )`,
		`( a ) ( b )`:                     `( a ) ( b )`,
		`f ( "unclosed ( `:                `f( "unclosed ( `,
		`x = function ( a ) { g ( a ); }`: `x = function ( a ) { g( a ); }`,
	} {
		if got := JoinCalls(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// A <cffunction>'s attributes are read however long the ones before them are.
func TestAFunctionTagIsReadWhole(t *testing.T) {
	src := `<cfcomponent><cffunction hint="` + strings.Repeat("a long hint ", 40) + `" returntype="Bean" access="private" name="save"></cffunction></cfcomponent>`

	pr := Parse("file:///Svc.cfc", src)
	if len(pr.Scopes) != 1 || pr.Scopes[0].Name != "save" || pr.Scopes[0].Access != "private" || pr.Scopes[0].ReturnType != "Bean" {
		t.Errorf("scopes: %+v", pr.Scopes)
	}
}

func TestAnEntityNameNeedsNoQuotes(t *testing.T) {
	for _, src := range []string{`<cfcomponent entityName=user table=tusers>`, `<cfcomponent table="tusers" entityname="user">`, `component entityName=user {`} {
		pr := Parse("file:///User.cfc", src)
		if got := pr.EntityName(); got != "user" {
			t.Errorf("%s: %q", src, got)
		}
	}
}
