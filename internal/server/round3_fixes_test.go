package server

import (
	"strings"
	"testing"

	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
)

func TestWillRenameFilesUpdatesWheelsSingularResourceAndRoot(t *testing.T) {
	a := newRoutedApp(t, "wheels", map[string]string{
		"config/routes.cfm": `<cfscript>
mapper()
	.resource("user")
	.root(to="home##index")
.end();
</cfscript>`,
		"app/controllers/Users.cfc": `component extends="Controller" { function show() {} }`,
		"app/controllers/Home.cfc":  `component extends="Controller" { function index() {} }`,
	})

	moved := a.moveFile(t, "app/controllers/Users.cfc", "app/controllers/Accounts.cfc")
	if got := moved["config/routes.cfm"]; !strings.Contains(got, `controller="accounts"`) {
		t.Fatalf("expected config/routes.cfm to update singular .resource(\"user\") when Users.cfc moves, got:\n%s", got)
	}
}

func TestInjectedAtMultiLineCallAndWireBoxChain(t *testing.T) {
	a := newRoutedApp(t, "coldbox", map[string]string{
		"config/WireBox.cfc":     "component {\n\tfunction configure() {\n\t\tmap(\"Auth\")\n\t\t\t.to(\"models.AuthService\");\n\t}\n}\n",
		"models/AuthService.cfc": `component { function check() {} }`,
		"handlers/main.cfc":      "component {\n\tfunction index() {\n\t\tgetInstance(\n\t\t\t\"AuthService\"\n\t\t).check();\n\t}\n}\n",
	})

	for file, snippet := range map[string]string{
		"handlers/main.cfc":  `"Auth|Service"`,
		"config/WireBox.cfc": `"models.Auth|Service"`,
	} {
		docURI, pos := a.at(t, file, snippet)

		got, err := a.handleDefinition(t.Context(), mustMarshal(protocol.DefinitionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI}, Position: pos,
		}))
		if err != nil {
			t.Fatal(err)
		}

		loc, ok := got.(protocol.Location)
		if !ok {
			t.Fatalf("%s (%s): expected Location, got %T %v", file, snippet, got, got)
		}

		if rel, _ := cfpath.Under(cfpath.FromURI(string(loc.URI)), a.root); rel != "models/AuthService.cfc" {
			t.Errorf("%s (%s): got %s, want models/AuthService.cfc", file, snippet, rel)
		}
	}
}

func TestOpenQuoteOnLineDistinguishesClosedStrings(t *testing.T) {
	t.Parallel()

	closed := `if (x == "a") svc.`
	if got := openQuoteOnLine(closed, len(closed)); got != -1 {
		t.Fatalf("expected -1 after closed string, got %d", got)
	}

	open := `getInstance("User`
	if got := openQuoteOnLine(open, len(open)); got != strings.IndexByte(open, '"') {
		t.Fatalf("expected quote offset %d, got %d", strings.IndexByte(open, '"'), got)
	}
}

func TestMultiPositionalWheelsAssociationNotCorruptedOnRename(t *testing.T) {
	a := newRoutedApp(t, "wheels", map[string]string{
		"config/routes.cfm":    `<cfscript>mapper().end();</cfscript>`,
		"app/models/User.cfc":  `component extends="Model" { function config() { hasMany("tweets", "authorId"); } }`,
		"app/models/Tweet.cfc": `component extends="Model" {}`,
	})

	moved := a.moveFile(t, "app/models/Tweet.cfc", "app/models/Post.cfc")
	if got, changed := moved["app/models/User.cfc"]; changed {
		t.Fatalf("expected multi-positional hasMany not to emit invalid mixed-args CFML, got:\n%s", got)
	}
}
