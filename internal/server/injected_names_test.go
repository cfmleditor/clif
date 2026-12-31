package server

import (
	"strings"
	"testing"

	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
)

func wireBoxApp() map[string]string {
	return map[string]string{
		"config/WireBox.cfc":              `component { function configure() { map( "Auth" ).to( "models.security.AuthService" ); mapPath( "models.UserService" ); } }`,
		"config/ColdBox.cfc":              `component { function configure() { layoutSettings = { defaultLayout : "Main.cfm" }; } }`,
		"models/UserService.cfc":          `component { property name="auth" inject="provider:Auth"; property name="svc" inject="AuthService"; function list() {} }`,
		"models/security/AuthService.cfc": `component { function check() {} }`,
		"handlers/main.cfc": `component {
	property name="userService" inject="UserService";
	property name="other" inject="id:OtherService";
	property name="userService" inject;
	function index( event ) {
		getInstance( "UserService" ).list();
		event.setView( view = "main/index", layout = "Main" );
		event.setLayout( "Main" ).setLayout( "Other" );
	}
}`,
		"layouts/Main.cfm":     `x`,
		"views/main/index.cfm": `<cfset users = getInstance( "UserService" )>`,
	}
}

// WireBox finds a component by its file's name: renamed, each injection of it
// failed.
func TestRenamingAServiceChangesItsInjections(t *testing.T) {
	a := newRoutedApp(t, "coldbox", wireBoxApp())
	handler := strings.ReplaceAll(a.files["handlers/main.cfc"], `"UserService"`, `"MemberService"`)

	wantFiles(t, a.moveFile(t, "models/UserService.cfc", "models/MemberService.cfc"), map[string]string{
		"config/WireBox.cfc":   strings.Replace(a.files["config/WireBox.cfc"], "models.UserService", "models.MemberService", 1),
		"handlers/main.cfc":    strings.Replace(handler, "inject;", `inject="memberService";`, 1),
		"views/main/index.cfm": strings.Replace(a.files["views/main/index.cfm"], "UserService", "MemberService", 1),
	})

	// The id a binder gives stays, and names it by the new path.
	wantFiles(t, a.moveFile(t, "models/security/AuthService.cfc", "models/security/LoginService.cfc"), map[string]string{
		"config/WireBox.cfc":     strings.Replace(a.files["config/WireBox.cfc"], "security.AuthService", "security.LoginService", 1),
		"models/UserService.cfc": strings.Replace(a.files["models/UserService.cfc"], `"AuthService"`, `"LoginService"`, 1),
	})

	// In another folder it has the id it had.
	wantFiles(t, a.moveFile(t, "models/UserService.cfc", "models/security/UserService.cfc"), map[string]string{
		"config/WireBox.cfc": strings.Replace(a.files["config/WireBox.cfc"], "models.UserService", "models.security.UserService", 1),
	})
}

func TestRenamingALayoutChangesWhereItIsNamed(t *testing.T) {
	a := newRoutedApp(t, "coldbox", wireBoxApp())

	wantFiles(t, a.moveFile(t, "layouts/Main.cfm", "layouts/Site.cfm"), map[string]string{
		"config/ColdBox.cfc": strings.Replace(a.files["config/ColdBox.cfc"], "Main.cfm", "Site.cfm", 1),
		"handlers/main.cfc":  strings.ReplaceAll(a.files["handlers/main.cfc"], `"Main"`, `"Site"`),
	})
}

func TestDefinitionOfAnInjectionAndALayout(t *testing.T) {
	a := newRoutedApp(t, "coldbox", wireBoxApp())

	for snippet, want := range map[string]string{
		`property name="userService" inject="User|Service"`: "models/UserService.cfc",
		`layout = "Ma|in"`:     "layouts/Main.cfm",
		`setLayout( "Ma|in" )`: "layouts/Main.cfm",
	} {
		docURI, pos := a.at(t, "handlers/main.cfc", snippet)

		got, err := a.handleDefinition(t.Context(), mustMarshal(protocol.DefinitionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI}, Position: pos,
		}))
		if err != nil {
			t.Fatal(err)
		}

		loc, _ := got.(protocol.Location)
		if rel, _ := cfpath.Under(cfpath.FromURI(string(loc.URI)), a.root); rel != want {
			t.Errorf("%s: got %v, want %s", snippet, got, want)
		}
	}
}
