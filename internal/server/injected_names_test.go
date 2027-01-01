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

// said is what the rename told the user.
func said(a *routedApp) *messageConn {
	conn := &messageConn{}
	a.conn = conn

	return conn
}

func TestRenamingAWheelsModelChangesWhereItIsNamed(t *testing.T) {
	a := newRoutedApp(t, "wheels", map[string]string{
		"config/routes.cfm":         `<cfscript>mapper().end();</cfscript>`,
		"app/models/User.cfc":       `component extends="Model" { function config() { hasMany( "tweets" ); hasMany( name="replies", modelName="Tweet" ); } }`,
		"app/models/Tweet.cfc":      `component extends="Model" { function config() { belongsTo( name="user" ); } }`,
		"app/controllers/Users.cfc": `component extends="Controller" { function index() { model( "Tweet" ).findAll(); model( name="tweet" ).new(); data.model( "#x#" ); } }`,
	})
	conn := said(a)

	wantFiles(t, a.moveFile(t, "app/models/Tweet.cfc", "app/models/Post.cfc"), map[string]string{
		"app/models/User.cfc":       `component extends="Model" { function config() { hasMany( name="tweets", modelName="Post" ); hasMany( name="replies", modelName="Post" ); } }`,
		"app/controllers/Users.cfc": `component extends="Controller" { function index() { model( "Post" ).findAll(); model( name="post" ).new(); data.model( "#x#" ); } }`,
	})

	if len(conn.messages) != 1 || !strings.Contains(conn.messages[0], "the table and the foreign keys of Post") {
		t.Errorf("said %q", conn.messages)
	}
}

func TestRenamingAnEntityChangesWhereItIsNamed(t *testing.T) {
	a := newRoutedApp(t, "", map[string]string{
		"model/User.cfc": `component persistent="true" { property name="id" fieldtype="id"; }`,
		"model/Post.cfc": `component persistent="true" entityname="Article" { property name="id" fieldtype="id"; }`,
		"x.cfc": `component { function a() {
	entityNew( "User" ); entityLoad( "User", { id : 1 } ); entityLoadByPK( "User", 1 ); entityNew( "Article" );
	ormExecuteQuery( "from User where id = 1" ); ormExecuteQuery( "from Article" ); ormExecuteQuery(
} }`,
	})
	conn := said(a)

	wantFiles(t, a.moveFile(t, "model/User.cfc", "model/Member.cfc"), map[string]string{
		"x.cfc": strings.Replace(strings.ReplaceAll(a.files["x.cfc"], `"User"`, `"Member"`), `"from Member`, `"from User`, 1),
	})

	if len(conn.messages) != 1 || !strings.Contains(conn.messages[0], "HQL that may name it was not changed, at ") || !strings.HasSuffix(conn.messages[0], "/x.cfc:3.") {
		t.Errorf("said %q", conn.messages)
	}

	// An entity that says its name keeps it.
	wantFiles(t, a.moveFile(t, "model/Post.cfc", "model/Story.cfc"), map[string]string{})
}

func TestRenamingABeanChangesWhereItIsAskedFor(t *testing.T) {
	a := newRoutedApp(t, "fw1", map[string]string{
		"Application.cfc":            `component extends="framework.one" { variables.framework = { diLocations = "model,controllers" }; }`,
		"model/services/user.cfc":    `component accessors=true { property userDao; }`,
		"model/services/userDao.cfc": `component { function all() {} }`,
		"controllers/main.cfc": `component accessors=true {
	property userService;
	function index( rc ) { getBeanFactory().getBean( "userDao" ).all(); getBeanFactory().getBean( "userService" ); getBean( "other" ); }
}`,
	})
	conn := said(a)

	wantFiles(t, a.moveFile(t, "model/services/userDao.cfc", "model/services/memberDao.cfc"), map[string]string{
		"controllers/main.cfc": strings.Replace(a.files["controllers/main.cfc"], `"userDao"`, `"memberDao"`, 1),
	})
	wantFiles(t, a.moveFile(t, "model/services/user.cfc", "model/services/member.cfc"), map[string]string{
		"controllers/main.cfc": strings.Replace(a.files["controllers/main.cfc"], `"userService"`, `"memberService"`, 1),
	})

	// The property's name is its variable's, and is not changed.
	want := []string{"at services/user.cfc:1.", "at controllers/main.cfc:2."}
	if len(conn.messages) != 2 || !strings.HasSuffix(conn.messages[0], want[0]) || !strings.HasSuffix(conn.messages[1], want[1]) {
		t.Errorf("said %q, want %q", conn.messages, want)
	}
}
