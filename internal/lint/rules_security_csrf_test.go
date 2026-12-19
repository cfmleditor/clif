package lint

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/lint/report"
)

func runCSRFRule(t *testing.T, code, filename, src string, params map[string]any) []string {
	t.Helper()

	runner := NewNativeRunner(DefaultRegistry, "", "test")
	runner.SetConfigOverrides(ConfigOverrides{
		Includes:   []string{code},
		Parameters: params,
	})

	run, err := runner.LintContent(context.Background(), []report.Source{{Path: filename, Content: []byte(src)}})
	if err != nil {
		t.Fatalf("LintContent: %v", err)
	}

	var got []string

	for i := range run.Issues {
		if run.Issues[i].ID == code {
			got = append(got, run.Issues[i].Message)
		}
	}

	return got
}

func TestCSRFMissingToken_ColdBoxAllowedMethods(t *testing.T) {
	handler := `component {
	this.allowedMethods = {
		index: "GET",
		save: "POST",
		remove: "POST,DELETE",
		annotated: "POST",
		checked: "PUT"
	};

	function index(event, rc, prc) {
		event.setView("items/index");
	}

	function save(event, rc, prc) {
		itemService.save(rc.item);
	}

	function remove(event, rc, prc) {
		cbcsrf.verify(rc.csrf);
		itemService.delete(rc.id);
	}

	function annotated(event, rc, prc) verifycsrf {
		itemService.save(rc.item);
	}

	function checked(event, rc, prc) {
		if (!csrfVerifyToken(rc.token)) { abort; }
		itemService.update(rc.item);
	}
}
`

	got := runCSRFRule(t, "CSRF_MISSING_TOKEN", "handlers/Items.cfc", handler, nil)
	if len(got) != 1 || !strings.Contains(got[0], "'save'") {
		t.Fatalf("expected 1 finding for save, got %d: %v", len(got), got)
	}

	// preHandler with verifier covers all actions in the handler.
	withPreHandler := `component {
	this.allowedMethods = { save: "POST" };
	function preHandler(event, rc, prc) {
		csrfVerifyToken(rc.token);
	}
	function save(event, rc, prc) {
		itemService.save(rc.item);
	}
}
`
	if got := runCSRFRule(t, "CSRF_MISSING_TOKEN", "handlers/Safe.cfc", withPreHandler, nil); len(got) != 0 {
		t.Fatalf("expected 0 findings when preHandler verifies CSRF, got %v", got)
	}

	// Component-level verifycsrf annotation suppresses all actions.
	compAnnotated := `component verifycsrf {
	this.allowedMethods = { save: "POST" };
	function save(event, rc, prc) {}
}
`
	if got := runCSRFRule(t, "CSRF_MISSING_TOKEN", "handlers/Annotated.cfc", compAnnotated, nil); len(got) != 0 {
		t.Fatalf("expected 0 findings with component verifycsrf, got %v", got)
	}

	// Global cbcsrf enableAutoVerifier in config/ColdBox.cfc suppresses handlers.
	dir := t.TempDir()
	cfgDir := filepath.Join(dir, "config")
	handlersDir := filepath.Join(dir, "handlers")

	if err := os.MkdirAll(cfgDir, 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(handlersDir, 0o750); err != nil {
		t.Fatal(err)
	}

	cbConfig := `component {
	function configure() {
		moduleSettings = { cbcsrf: { enableAutoVerifier: true } };
	}
}
`

	if err := os.WriteFile(filepath.Join(cfgDir, "ColdBox.cfc"), []byte(cbConfig), 0o600); err != nil {
		t.Fatal(err)
	}

	handlerPath := filepath.Join(handlersDir, "Items.cfc")
	if err := os.WriteFile(handlerPath, []byte(handler), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := runCSRFRule(t, "CSRF_MISSING_TOKEN", handlerPath, handler, nil); len(got) != 0 {
		t.Fatalf("expected 0 findings with cbcsrf enableAutoVerifier=true, got %v", got)
	}
}

func TestCSRFMissingToken_WheelsController(t *testing.T) {
	unprotected := `component extends="Controller" {
	function config() {
		verifies(only="create,delete", post=true);
	}
	function index() {}
	function create() {}
	function delete() {
		csrfVerifyToken(params.token);
	}
}
`

	got := runCSRFRule(t, "CSRF_MISSING_TOKEN", "controllers/Orders.cfc", unprotected, nil)
	if len(got) != 1 || !strings.Contains(got[0], "'create'") {
		t.Fatalf("expected 1 finding for create, got %d: %v", len(got), got)
	}

	// protectFromForgery() in local config() covers all actions except excluded ones.
	localProtected := `component extends="Controller" {
	function config() {
		protectFromForgery(except="webhook");
		verifies(only="create,webhook", post=true);
	}
	function create() {}
	function webhook() {}
}
`

	got = runCSRFRule(t, "CSRF_MISSING_TOKEN", "controllers/Orders.cfc", localProtected, nil)
	if len(got) != 1 || !strings.Contains(got[0], "'webhook'") {
		t.Fatalf("expected 1 finding for excluded webhook, got %d: %v", len(got), got)
	}

	// Parent controllers/Controller.cfc with protectFromForgery() covers child controllers.
	dir := t.TempDir()
	ctrlDir := filepath.Join(dir, "controllers")

	if err := os.MkdirAll(ctrlDir, 0o750); err != nil {
		t.Fatal(err)
	}

	baseCtrl := `component extends="wheels.Controller" {
	function config() {
		protectFromForgery();
	}
}
`

	if err := os.WriteFile(filepath.Join(ctrlDir, "Controller.cfc"), []byte(baseCtrl), 0o600); err != nil {
		t.Fatal(err)
	}

	childPath := filepath.Join(ctrlDir, "Orders.cfc")
	if err := os.WriteFile(childPath, []byte(unprotected), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := runCSRFRule(t, "CSRF_MISSING_TOKEN", childPath, unprotected, nil); len(got) != 0 {
		t.Fatalf("expected 0 findings when base Controller.cfc calls protectFromForgery(), got %v", got)
	}
}

func TestCSRFMissingToken_RemoteFunctionsAndCustomVerifier(t *testing.T) {
	src := `component {
	remote function getUsers() {
		return queryExecute("SELECT id FROM users");
	}
	remote function updateProfile(required string name) {
		queryExecute("UPDATE users SET name = :n", {n: arguments.name});
	}
	remote function getAndAudit() {
		entitySave(new AuditLog());
	}
	remote function deleteAccount() {
		security.checkToken(form.tok);
		entityDelete(user);
	}
	// @CFLintIgnore CSRF_MISSING_TOKEN
	remote function resetAccount() {
		entitySave(user);
	}
}
`

	got := runCSRFRule(t, "CSRF_MISSING_TOKEN", "api/Account.cfc", src, map[string]any{
		"CSRFChecker.verifiers": []any{"security.checkToken"},
	})
	if len(got) != 2 {
		t.Fatalf("expected 2 findings (updateProfile + getAndAudit), got %d: %v", len(got), got)
	}

	// globalProtection suppresses everything.
	globalParams := map[string]any{"CSRFChecker.globalProtection": "true"}
	if got := runCSRFRule(t, "CSRF_MISSING_TOKEN", "api/Account.cfc", src, globalParams); len(got) != 0 {
		t.Fatalf("expected 0 findings with globalProtection=true, got %v", got)
	}
}

func TestCSRFMissingToken_MutatingCFM(t *testing.T) {
	bad := `<cfif cgi.request_method EQ "POST">
	<cfquery name="q" datasource="app">
		UPDATE accounts SET status = <cfqueryparam value="#form.status#">
	</cfquery>
</cfif>
`
	if got := runCSRFRule(t, "CSRF_MISSING_TOKEN", "save.cfm", bad, nil); len(got) != 1 {
		t.Fatalf("expected 1 finding for mutating POST cfm, got %d: %v", len(got), got)
	}

	// Read-only SELECT stays quiet.
	readOnly := `<cfif structKeyExists(form, "q")>
	<cfquery name="r" datasource="app">
		SELECT id FROM accounts WHERE name = <cfqueryparam value="#form.q#">
	</cfquery>
</cfif>
`
	if got := runCSRFRule(t, "CSRF_MISSING_TOKEN", "search.cfm", readOnly, nil); len(got) != 0 {
		t.Fatalf("expected 0 findings for SELECT-only cfm, got %v", got)
	}

	// Protected POST cfm stays quiet.
	safe := `<cfif cgi.request_method EQ "POST">
	<cfif NOT csrfVerifyToken(form.token)><cfabort></cfif>
	<cffile action="delete" file="#target#">
</cfif>
`
	if got := runCSRFRule(t, "CSRF_MISSING_TOKEN", "delete.cfm", safe, nil); len(got) != 0 {
		t.Fatalf("expected 0 findings when csrfVerifyToken is present, got %v", got)
	}
}

func TestCSRFMissingFormToken(t *testing.T) {
	src := `<form method="get" action="/search">
	<input type="text" name="q">
</form>

<form method="post" action="/save">
	<input type="text" name="title">
</form>

<form method="post" action="/safe1">
	<input type="hidden" name="token" value="#csrfGenerateToken()#">
</form>

<form method="post" action="/safe2">
	#csrf()#
</form>

<form method="post" action="/safe3">
	<input type="hidden" name="csrf_token" value="#session.tok#">
</form>

<form method="post" action="/custom">
	#myCsrfField()#
</form>

<!--- @CFLintIgnore CSRF_MISSING_FORM_TOKEN --->
<form method="post" action="/ignored">
	<input type="text" name="x">
</form>

<cfform method="post" action="/cfbad">
	<cfinput name="title">
</cfform>
`

	got := runCSRFRule(t, "CSRF_MISSING_FORM_TOKEN", "views/edit.cfm", src, map[string]any{
		"CSRFChecker.formHelpers": []any{"myCsrfField"},
	})
	if len(got) != 2 {
		t.Fatalf("expected 2 findings (1 <form> + 1 <cfform>), got %d: %v", len(got), got)
	}
}
