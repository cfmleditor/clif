package resolve

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/frameworkapi"
)

// TestAModulesHelperComesFromItsStubWhenTheModuleIsAbsent: ContentBox depends
// on cbmessagebox and does not ship it, so cbMessageBox() — which the module's
// mixins.cfm declares for every handler and view — was 275 findings. The
// contentbox preset brings the module's stub helper, offered last. Without the
// preset, or from a file the helpers do not reach, the call is still reported,
// and a method the module's MessageBox lacks is reported too.
func TestAModulesHelperComesFromItsStubWhenTheModuleIsAbsent(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"handlers/Main.cfc": `component { function run(){ cbMessageBox().warn( "x" ); cbMessageBox().nope(); } }`,
		"models/User.cfc":   `component { function run(){ cbMessageBox().warn( "x" ); } }`,
	})

	scope := func(path string) bool { return strings.Contains(filepath.ToSlash(path), "/handlers/") }

	got := reasonsWith(t, &Resolver{HelperScope: scope, Stubs: frameworkapi.For([]string{"contentbox"})}, dir, "handlers/Main.cfc")
	if got["cbMessageBox.warn"] != "" || got["cbMessageBox"] != "" {
		t.Errorf("stubbed helper not found: %v", got)
	}

	if !strings.Contains(got["cbMessageBox.nope"], "not found in") {
		t.Errorf("a method MessageBox lacks was accepted: %q", got["cbMessageBox.nope"])
	}

	expectReasons(t, reasonsWith(t, &Resolver{HelperScope: scope, Stubs: frameworkapi.For([]string{"coldbox"})}, dir, "handlers/Main.cfc"), map[string]string{
		"cbMessageBox":      "no qualifier, not in file",
		"cbMessageBox.warn": "chained on 'cbMessageBox', which is not found (calling 'warn')",
		"cbMessageBox.nope": "chained on 'cbMessageBox', which is not found (calling 'nope')",
	})
	expectReasons(t, reasonsWith(t, &Resolver{HelperScope: scope, Stubs: frameworkapi.For([]string{"contentbox"})}, dir, "models/User.cfc"), map[string]string{
		"cbMessageBox":      "no qualifier, not in file",
		"cbMessageBox.warn": "chained on 'cbMessageBox', which is not found (calling 'warn')",
	})
}

// TestAValidationResultIsTypedFromTheStubbedHelper: ContentBox's handlers write
// `var vResults = validate( … )` and then `vResults.hasErrors()`. cbvalidation
// is not shipped, and validate() is a helper the parse cannot see, so the
// variable is typed at lookup from the stub's declared ValidationResult. A
// method the result lacks is still reported.
func TestAValidationResultIsTypedFromTheStubbedHelper(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"handlers/Main.cfc": `component {
	function save(){
		var vResults = validate( target = rc, excludes = "password" );
		if ( !vResults.hasErrors() ) {}
		vResults.getAllErrors();
		vResults.nope();
	}
}`,
	})

	scope := func(path string) bool { return strings.Contains(filepath.ToSlash(path), "/handlers/") }

	got := reasonsWith(t, &Resolver{HelperScope: scope, Stubs: frameworkapi.For([]string{"contentbox"})}, dir, "handlers/Main.cfc")
	if got["vResults.hasErrors"] != "" || got["vResults.getAllErrors"] != "" {
		t.Errorf("validation result not typed: %v", got)
	}

	if !strings.Contains(got["vResults.nope"], "not found in") {
		t.Errorf("a method ValidationResult lacks was accepted: %q", got["vResults.nope"])
	}
}

// TestCBSecurityHelpersComeFromTheirStubs: jwtAuth() and cbSecure() are
// cbsecurity's helpers, each a WireBox instance, and ContentBox chains on them.
func TestCBSecurityHelpersComeFromTheirStubs(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"handlers/Main.cfc": `component { function run(){ jwtAuth().fromUser( u ); jwtAuth().getTokenStorage().clearAll(); cbSecure().secure( "x" ); jwtAuth().nope(); } }`,
	})

	scope := func(path string) bool { return strings.Contains(filepath.ToSlash(path), "/handlers/") }

	r := &Resolver{HelperScope: scope, Stubs: frameworkapi.For([]string{"contentbox"})}

	got := reasonsWith(t, r, dir, "handlers/Main.cfc")
	if got["jwtAuth.fromUser"] != "" || got["cbSecure.secure"] != "" {
		t.Errorf("cbsecurity helpers not typed: %v", got)
	}

	contract := r.FuncLookup(dir)("cbsecurity.models.jwt.JwtService", "getTokenStorage")
	if reason, ok := got["jwtAuth.getTokenStorage.clearAll"]; !ok || reason != "" || !strings.HasSuffix(contract, "IJwtStorage") || r.ResolveFunc(contract, "clearAll", dir) == nil {
		t.Log(contract)
		t.Fatal(got)
	}

	if !strings.Contains(got["jwtAuth.nope"], "not found in") {
		t.Errorf("a method JwtService lacks was accepted: %q", got["jwtAuth.nope"])
	}
}

func TestContentBoxCSRFHelpers(t *testing.T) {
	dir := t.TempDir()

	const handler = `component { function run(){ csrfToken(); csrfVerify("x"); csrfField(); csrf(); csrfRotate(); csrfTypo(); } }`
	writeFiles(t, dir, map[string]string{
		"handlers/Main.cfc": handler,
		"views/form.cfm":    `<cfoutput>#csrfToken()#</cfoutput>`,
		"models/User.cfc":   handler,
	})

	scope := func(path string) bool {
		path = filepath.ToSlash(path)

		return strings.Contains(path, "/handlers/") || strings.Contains(path, "/views/")
	}
	scan := func(preset, page string) map[string]string {
		return reasonsWith(t, &Resolver{HelperScope: scope, Stubs: frameworkapi.For([]string{preset})}, dir, page)
	}
	expectReasons(t, scan("contentbox", "handlers/Main.cfc"), map[string]string{
		"csrfToken": "", "csrfVerify": "", "csrfField": "", "csrf": "", "csrfRotate": "",
		"csrfTypo": "no qualifier, not in file",
	})
	expectReasons(t, scan("contentbox", "views/form.cfm"), map[string]string{"csrfToken": ""})

	if scan("coldbox", "handlers/Main.cfc")["csrfVerify"] == "" || scan("contentbox", "models/User.cfc")["csrfToken"] == "" {
		t.Error("module helpers escaped their preset or helper scope")
	}
}
