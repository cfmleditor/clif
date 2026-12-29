package server

import (
	"context"
	"strings"
	"testing"

	"go.lsp.dev/protocol"
)

// Go to definition knew fewer ways to name a component than a file rename did.
func TestAComponentIsFoundHoweverItIsNamed(t *testing.T) {
	for _, src := range []string{
		`component { function f() { new "models.S|vc"(); } }`,
		`component { function f() { createObject( "component", "models/Svc|" ); } }`,
		"component { function f() { new\nmodels.S|vc(); } }",
		`component { function f() { new /* c */ models.Sv|c(); } }`,
		"import models.|Svc;\ncomponent { }",
		`component { property name="s" fieldtype="many-to-one" cfc="mod|els.Svc"; }`,
		`component { property models.S|vc s; }`,
		`component extends = "models.S|vc" { }`,
		`component { function f() { invoke( "models.S|vc", "ping" ); } }`,
		`component { function f() { cfobject( component = "models.S|vc", name = "s" ); } }`,
		`<cfcomponent><cfproperty name="s" cfc="models.S|vc"></cfcomponent>`,
		// What each of these holds or extends.
		`component { function f() { var s = createObject( "models.Svc" ); s.pi|ng(); } }`,
		`final component extends="models.Svc" { function f() { pi|ng(); } }`,
		`<cfcomponent><cffunction name="f"><cfobject component="models.Svc" name="local.s"><cfset s.pi|ng()></cffunction></cfcomponent>`,
		`<cfcomponent><cffunction name="f"><cfset var s = createObject( "models.Svc" )><cfset s.pi|ng()></cffunction></cfcomponent>`,
	} {
		s, _, at := calledWorkspace(t, [][2]string{
			{"Use.cfc", strings.Replace(src, "|", "", 1)},
			{"models/Svc.cfc", "component { function ping() {} }"},
			{"Decoy.cfc", "component { function ping() {} }"},
		})

		got, err := s.handleDefinition(context.Background(), at(src))
		if err != nil {
			t.Fatal(err)
		}

		if loc, ok := got.(protocol.Location); !ok || !strings.HasSuffix(string(loc.URI), "models/Svc.cfc") {
			t.Errorf("%s: defined at %v", src, got)
		}
	}
}
