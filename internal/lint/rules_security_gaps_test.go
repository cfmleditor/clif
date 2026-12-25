package lint

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSecurityGap_InsecureCookieSameSiteAndDynamic(t *testing.T) {
	src := `<cfcookie name="session_pref" value="1" httpOnly="true" secure="true">
<cfcookie name="safe_pref" value="1" httpOnly="true" secure="true" sameSite="Lax">
<cfcookie name="dyn_pref" value="1" httpOnly="#useHttpOnly#" secure="#useSecure#" sameSite="#sitePolicy#">
<cfcookie name="del_pref" expires="now">
<!--- @CFLintIgnore INSECURE_COOKIE --->
<cfcookie name="ignored_pref" value="1" httpOnly="true" secure="true">
`

	got := runSecurityRule(t, "INSECURE_COOKIE", "prefs.cfm", src)
	if len(got) != 1 || !strings.Contains(strings.ToLower(got[0]), "samesite") {
		t.Fatalf("expected 1 missing-sameSite INSECURE_COOKIE finding, got %d: %v", len(got), got)
	}
}

func TestSecurityGap_InsecureAppSettingsMissingSessionCookie(t *testing.T) {
	// 1. Positive: sessionManagement = true with no sessionCookie settings -> 1 finding mentioning server-level settings.
	missing := `component {
	this.name = "demo_app";
	this.sessionManagement = true;
}
`

	got := runSecurityRule(t, "INSECURE_APP_SETTINGS", "Application.cfc", missing)
	if len(got) != 1 || !strings.Contains(strings.ToLower(got[0]), "server-level") {
		t.Fatalf("expected 1 INSECURE_APP_SETTINGS finding mentioning server-level settings, got %d: %v", len(got), got)
	}

	// 2. Partial: only httpOnly set -> 1 finding reporting missing secure & sameSite.
	partial := `component {
	this.sessionManagement = true;
	this.sessionCookie.httpOnly = true;
}
`

	got = runSecurityRule(t, "INSECURE_APP_SETTINGS", "Application.cfc", partial)
	if len(got) != 1 || !strings.Contains(got[0], "secure") || !strings.Contains(got[0], "sameSite") || strings.Contains(got[0], "missing: httpOnly") {
		t.Fatalf("expected 1 finding naming secure and sameSite only, got %d: %v", len(got), got)
	}

	// 3. Negative: all three set via struct literal -> 0 findings.
	complete := `component {
	this.sessionManagement = true;
	this.sessionCookie = { httpOnly: true, secure: true, sameSite: "Lax" };
}
`
	if got := runSecurityRule(t, "INSECURE_APP_SETTINGS", "Application.cfc", complete); len(got) != 0 {
		t.Fatalf("expected 0 findings when all sessionCookie attributes set, got %d: %v", len(got), got)
	}

	// 4. Negative: sessionManagement disabled -> 0 findings.
	disabled := `component {
	this.sessionManagement = false;
}
`
	if got := runSecurityRule(t, "INSECURE_APP_SETTINGS", "Application.cfc", disabled); len(got) != 0 {
		t.Fatalf("expected 0 findings when sessionManagement is false, got %d: %v", len(got), got)
	}

	// 5. Suppression: // cflint ignore:INSECURE_APP_SETTINGS suppresses it.
	suppressed := `component {
	this.sessionManagement = true; // cflint ignore:INSECURE_APP_SETTINGS
}
`
	if got := runSecurityRule(t, "INSECURE_APP_SETTINGS", "Application.cfc", suppressed); len(got) != 0 {
		t.Fatalf("expected 0 findings when suppressed, got %d: %v", len(got), got)
	}
}

func TestSecurityGap_InsecureAppSettingsInheritedSessionCookie(t *testing.T) {
	dir := t.TempDir()
	basePath := filepath.Join(dir, "BaseApp.cfc")
	childDir := filepath.Join(dir, "sub")

	if err := os.MkdirAll(childDir, 0o755); err != nil {
		t.Fatal(err)
	}

	childPath := filepath.Join(childDir, "Application.cfc")

	baseSrc := `component {
	this.sessionCookie = { httpOnly: true, secure: true, sameSite: "Strict" };
}
`
	childSrc := `component extends="BaseApp" {
	this.name = "child_app";
	this.sessionManagement = true;
}
`

	if err := os.WriteFile(basePath, []byte(baseSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(childPath, []byte(childSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	rcPath := filepath.Join(dir, ".cflintrc")
	if err := os.WriteFile(rcPath, []byte(`{"inheritParent":false,"includes":[{"code":"INSECURE_APP_SETTINGS"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	runner := NewNativeRunner(DefaultRegistry, "", "test")
	runner.SetResolver(WorkspaceResolver(nil, []string{dir}, []string{dir}))

	run, err := runner.Lint(context.Background(), []string{childPath})
	if err != nil {
		t.Fatal(err)
	}

	if len(run.Issues) != 0 {
		t.Fatalf("expected 0 findings when parent BaseApp.cfc sets sessionCookie, got %+v", run.Issues)
	}
}

func runHardcodedPermRule(t *testing.T, filename, src string, params map[string]any) []string {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, filename)

	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	runner := NewNativeRunner(DefaultRegistry, "", "test")
	runner.SetConfigOverrides(ConfigOverrides{
		Includes:   []string{"HARDCODED_PERMISSION"},
		Parameters: params,
	})

	run, err := runner.Lint(context.Background(), []string{path})
	if err != nil {
		t.Fatal(err)
	}

	var msgs []string

	for i := range run.Issues {
		if run.Issues[i].ID == "HARDCODED_PERMISSION" {
			msgs = append(msgs, run.Issues[i].Message)
		}
	}

	return msgs
}

func TestSecurityGap_HardcodedPermission(t *testing.T) {
	params := map[string]any{
		"HardcodedPermissionChecker.attributes": []any{"ui:page@security", "ui:panel@perms"},
	}

	// 1. Positive: variable assigned only literal(s) and passed to configured tag attribute.
	pos := `<cfset perms = "V,E">
<ui:page security="#perms#">
</ui:page>
`

	got := runHardcodedPermRule(t, "view.cfm", pos, params)
	if len(got) != 1 || !strings.Contains(strings.ToLower(got[0]), "review") {
		t.Fatalf("expected 1 HARDCODED_PERMISSION finding worded as review, got %d: %v", len(got), got)
	}

	// 2. Positive even when another permission check appears on the page.
	withOtherCheck := `<cfif user.hasAccess("ADMIN")>
	<cfset perms = "V">
	<ui:page security="#perms#">
</cfif>
`
	if got := runHardcodedPermRule(t, "view2.cfm", withOtherCheck, params); len(got) != 1 {
		t.Fatalf("expected 1 finding even with permission check elsewhere, got %d: %v", len(got), got)
	}

	// 3. Negative: off when no config attributes are provided.
	if got := runHardcodedPermRule(t, "view.cfm", pos, nil); len(got) != 0 {
		t.Fatalf("expected 0 findings with no configured attributes, got %d: %v", len(got), got)
	}

	// 4. Negative: any non-literal assignment keeps the rule quiet.
	nonLit := `<cfset perms = "V">
<cfif isAdmin>
	<cfset perms = authService.getPerms(userId)>
</cfif>
<ui:page security="#perms#">
`
	if got := runHardcodedPermRule(t, "view3.cfm", nonLit, params); len(got) != 0 {
		t.Fatalf("expected 0 findings when variable has a non-literal assignment, got %d: %v", len(got), got)
	}

	// 5. Suppression: @CFLintIgnore HARDCODED_PERMISSION suppresses it.
	suppressed := `<cfset perms = "V,E">
<!--- @CFLintIgnore HARDCODED_PERMISSION --->
<ui:page security="#perms#">
`
	if got := runHardcodedPermRule(t, "view4.cfm", suppressed, params); len(got) != 0 {
		t.Fatalf("expected 0 findings when suppressed, got %d: %v", len(got), got)
	}
}

func TestSecurityGap_SecretInFormValue(t *testing.T) {
	src := `<cfoutput>
<input type="password" name="pwd" value="#user.password#">
<input type="password" name="empty_pwd" value="">
<input type="password" name="literal_pwd" value="static">
<input type="hidden" name="k" value="#cfg.api_key#">
<input type="text" name="t" value="#auth.accessToken#">
<input type="hidden" name="csrf_token" value="#csrfToken#">
<input type="hidden" name="x" value="#request.xsrfToken#">
<input type="text" name="username" value="#user.displayName#">
<!--- @CFLintIgnore SECRET_IN_FORM_VALUE --->
<input type="password" name="ignored_pwd" value="#user.password#">
</cfoutput>
`

	dir := t.TempDir()
	path := filepath.Join(dir, "form.cfm")

	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	runner := NewNativeRunner(DefaultRegistry, "", "test")
	runner.SetConfigOverrides(ConfigOverrides{Includes: []string{"SECRET_IN_FORM_VALUE"}})

	run, err := runner.Lint(context.Background(), []string{path})
	if err != nil {
		t.Fatal(err)
	}

	if len(run.Issues) != 3 {
		t.Fatalf("expected 3 SECRET_IN_FORM_VALUE findings (1 password + 2 hidden/text), got %d: %+v", len(run.Issues), run.Issues)
	}

	if run.Issues[0].Severity != "WARNING" || run.Issues[0].Locations[0].Line != 2 {
		t.Errorf("issue 0 = %+v, want WARNING on line 2", run.Issues[0].Issue)
	}

	if run.Issues[1].Severity != "INFO" || run.Issues[1].Locations[0].Line != 5 {
		t.Errorf("issue 1 = %+v, want INFO on line 5", run.Issues[1].Issue)
	}

	if run.Issues[2].Severity != "INFO" || run.Issues[2].Locations[0].Line != 6 {
		t.Errorf("issue 2 = %+v, want INFO on line 6", run.Issues[2].Issue)
	}
}

func TestSecurityGap_WindowOpenNoNoopener(t *testing.T) {
	src := `<script>
window.open(targetUrl, "_blank");
window.open(targetUrl, "_blank", "width=600,height=400");
window.open(targetUrl, "_blank", "noopener,noreferrer");
window.open(targetUrl, "_blank", "noreferrer");
window.open("/internal/help.cfm", "_blank");
window.open('reports/print.cfm?id=' + encodeURIComponent(id), 'printwin');
window.open(` + "`/internal/view?id=${id}`" + `, '_blank');
window.open('https://' + host, '_blank');
window.open('' + targetUrl, '_blank');
var w = window.open(targetUrl, "_blank");
if (w) { w.focus(); }
window.open(targetUrl, "_blank").focus();
function openIt(u) { return window.open(u, "_blank"); }
// window.open(commentedOut, "_blank");
window.open(ignoredUrl, "_blank"); // cflint ignore:WINDOW_OPEN_NO_NOOPENER
</script>
`

	got := runSecurityRule(t, "WINDOW_OPEN_NO_NOOPENER", "popup.cfm", src)
	if len(got) != 4 {
		t.Fatalf("expected 4 WINDOW_OPEN_NO_NOOPENER findings, got %d: %v", len(got), got)
	}
}

func TestSecurityGap_SSRFArgumentFlow(t *testing.T) {
	remoteSrc := `<cfcomponent>
<cffunction name="fetch" access="remote">
	<cfargument name="api_url" type="string" required="true">
	<cfset var target = trim(arguments.api_url) & "/">
	<cfhttp url="#target#latest" method="get" result="r">
</cffunction>
<cffunction name="fetchSafePath" access="remote">
	<cfargument name="slug" type="string" required="true">
	<cfhttp url="https://api.example.com/v1/#arguments.slug#" method="get" result="r">
</cffunction>
<cffunction name="fetchIgnored" access="remote">
	<cfargument name="api_url" type="string" required="true">
	<!--- @CFLintIgnore SSRF_CFHTTP --->
	<cfhttp url="#arguments.api_url#/latest" method="get" result="r">
</cffunction>
</cfcomponent>
`

	got := runSecurityRule(t, "SSRF_CFHTTP", "RemoteClient.cfc", remoteSrc)
	if len(got) != 1 {
		t.Fatalf("expected 1 SSRF_CFHTTP finding for remote function arg, got %d: %v", len(got), got)
	}

	publicSrc := `<cfcomponent>
<cffunction name="fetch" access="public">
	<cfargument name="api_url" type="string" required="true">
	<cfset var target = trim(arguments.api_url) & "/">
	<cfhttp url="#target#latest" method="get" result="r">
</cffunction>
<cffunction name="fetchInternal" access="private">
	<cfargument name="api_url" type="string" required="true">
	<cfhttp url="#arguments.api_url#/latest" method="get" result="r">
</cffunction>
<cffunction name="fetchSuppressed" access="public">
	<cfargument name="api_url" type="string" required="true">
	<!--- @CFLintIgnore SSRF_CFHTTP,SSRF_CFHTTP_ARG --->
	<cfhttp url="#arguments.api_url#/latest" method="get" result="r">
</cffunction>
</cfcomponent>
`

	// Public function without requestReachableComponents stays quiet under SSRF_CFHTTP.
	if got := runSecurityRule(t, "SSRF_CFHTTP", "PaymentClient.cfc", publicSrc); len(got) != 0 {
		t.Fatalf("expected 0 SSRF_CFHTTP findings for unconfigured public client, got %d: %v", len(got), got)
	}

	// Same public function fires under SSRF_CFHTTP when listed in requestReachableComponents.
	dir := t.TempDir()
	apiDir := filepath.Join(dir, "api")

	if err := os.MkdirAll(apiDir, 0o755); err != nil {
		t.Fatal(err)
	}

	apiPath := filepath.Join(apiDir, "DispatchEndpoint.cfc")
	if err := os.WriteFile(apiPath, []byte(publicSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	runner := NewNativeRunner(DefaultRegistry, "", "test")
	runner.SetConfigOverrides(ConfigOverrides{
		Includes: []string{"SSRF_CFHTTP"},
		Parameters: map[string]any{
			"SSRFChecker.requestReachableComponents": []any{"*/api/*.cfc"},
		},
	})

	run, err := runner.Lint(context.Background(), []string{apiPath})
	if err != nil {
		t.Fatal(err)
	}

	if len(run.Issues) != 1 || run.Issues[0].ID != "SSRF_CFHTTP" {
		t.Fatalf("expected 1 SSRF_CFHTTP finding for request-reachable component, got %+v", run.Issues)
	}

	// Lower-severity opt-in SSRF_CFHTTP_ARG flags public (not private) functions without config.
	if got := runSecurityRule(t, "SSRF_CFHTTP_ARG", "PaymentClient.cfc", publicSrc); len(got) != 1 {
		t.Fatalf("expected 1 SSRF_CFHTTP_ARG finding for public function, got %d: %v", len(got), got)
	}
}

func TestSecurityGap_XSSPartialExpressionMasking(t *testing.T) {
	src := `<cfoutput>
#encodeForHTML(url.a) & url.b#
#encodeForHTML(url.a & form.b)#
#val(url.id) & form.raw#
</cfoutput>
<cfscript>
writeOutput(encodeForHTML(url.a) & form.b);
writeOutput(encodeForHTML(url.a & form.b));
</cfscript>
`

	got := runSecurityRule(t, "XSS_UNESCAPED_OUTPUT", "partial.cfm", src)
	if len(got) != 3 {
		t.Fatalf("expected 3 XSS_UNESCAPED_OUTPUT findings for partially-encoded expressions, got %d: %v", len(got), got)
	}
}

func TestSecurityGap_XSSWrongEncodingContext(t *testing.T) {
	src := `<cfoutput>
<script>
var a = '#encodeForHTML(url.x)#';
var b = '#encodeForHTMLAttribute(name)#';
var c = '#encodeForJavaScript(url.x)#';
var d = "page.cfm?q=#encodeForURL(q)#";
</script>
<button onclick="go('#encodeForHTML(id)#')">bad</button>
<button onclick="go('#encodeForHTMLAttribute(encodeForJavaScript(id))#')">ok1</button>
<button onclick="go('#encodeForJavaScript(id)#')">ok2</button>
<a href="view.cfm?q=#encodeForHTML(q)#">bad url</a>
<a href="view.cfm?q=#encodeForURL(q)#">ok url</a>
<a href="#encodeForHTMLAttribute(fullUrl)#">ok full url</a>
<input value=#encodeForHTML(v)#>
<input value='#htmlEditFormat(v)#'>
<input value="#encodeForHTML(v)#">
<input value="#encodeForHTMLAttribute(v)#">
<div style="color:#encodeForHTML(c)#">bad style</div>
<div style="color:#encodeForCSS(c)#">ok style</div>
<p>#encodeForJavaScript(name)#</p>
<p>#encodeForHTML(name)#</p>
<!--- @CFLintIgnore XSS_WRONG_ENCODING_CONTEXT --->
<p>#encodeForJavaScript(suppressed)#</p>
</cfoutput>
<script>
var okWrapped = '<cfoutput>#encodeForJavaScript(name)#</cfoutput>';
var badWrapped = '<cfoutput>#encodeForHTML(name)#</cfoutput>';
</script>
`

	got := runSecurityRule(t, "XSS_WRONG_ENCODING_CONTEXT", "context.cfm", src)
	if len(got) != 9 {
		t.Fatalf("expected 9 XSS_WRONG_ENCODING_CONTEXT findings, got %d: %v", len(got), got)
	}
}

func TestSecurityGap_LegacyXSSEncoder(t *testing.T) {
	src := `<cfoutput>
#htmlEditFormat(name)#
#htmlCodeFormat(body)#
#urlEncodedFormat(q)#
#jsStringFormat(jsVal)#
#encodeForHTML(safe1)#
#encodeForHTMLAttribute(safe2)#
#encodeForURL(safe3)#
#encodeForJavaScript(safe4)#
<!--- @CFLintIgnore LEGACY_XSS_ENCODER --->
#htmlEditFormat(ignored)#
</cfoutput>
<cfscript>
x = htmlEditFormat(a);
y = encodeForHTML(b);
</cfscript>
`

	got := runSecurityRule(t, "LEGACY_XSS_ENCODER", "legacy.cfm", src)
	if len(got) != 5 {
		t.Fatalf("expected 5 LEGACY_XSS_ENCODER findings, got %d: %v", len(got), got)
	}
}

func TestSecurityGap_AuditCleanupEdgeCases(t *testing.T) {
	// 1. Host-locked local URL variable should not trigger SSRF_CFHTTP or SSRF_CFHTTP_ARG.
	ssrfSafeVar := `<cfcomponent>
<cffunction name="fetchBySlug" access="remote">
	<cfargument name="slug" type="string" required="true">
	<cfset var target = "https://api.example.com/v1/" & arguments.slug>
	<cfhttp url="#target#" method="get" result="r">
</cffunction>
</cfcomponent>
`
	if got := runSecurityRule(t, "SSRF_CFHTTP", "SafeVar.cfc", ssrfSafeVar); len(got) != 0 {
		t.Fatalf("expected 0 SSRF_CFHTTP findings for host-locked local var, got %d: %v", len(got), got)
	}

	// 2. Quoted '#' inside #...# should not truncate XSS_WRONG_ENCODING_CONTEXT.
	xssQuotedHash := `<cfoutput>
<button onclick="go('#encodeForHTMLAttribute("##" & encodeForJavaScript(id))#')">ok</button>
</cfoutput>
`
	if got := runSecurityRule(t, "XSS_WRONG_ENCODING_CONTEXT", "quoted.cfm", xssQuotedHash); len(got) != 0 {
		t.Fatalf("expected 0 XSS_WRONG_ENCODING_CONTEXT findings for quoted # inside encoder, got %d: %v", len(got), got)
	}

	// 3. Wrapper name inside a CFML string literal must not mask an unescaped sibling.
	xssStringWrapper := `<cfscript>
writeOutput("encodeForHTML(" & url.raw & ")");
</cfscript>
`
	if got := runSecurityRule(t, "XSS_UNESCAPED_OUTPUT", "strwrap.cfm", xssStringWrapper); len(got) != 1 {
		t.Fatalf("expected 1 XSS_UNESCAPED_OUTPUT finding when wrapper name is inside a string literal, got %d: %v", len(got), got)
	}

	// 4. Bracket notation this.sessionCookie["httpOnly"] counts for INSECURE_APP_SETTINGS.
	bracketApp := `component {
	this.sessionManagement = true;
	this.sessionCookie["httpOnly"] = true;
	this.sessionCookie["secure"] = true;
	this.sessionCookie["sameSite"] = "Strict";
}
`
	if got := runSecurityRule(t, "INSECURE_APP_SETTINGS", "Application.cfc", bracketApp); len(got) != 0 {
		t.Fatalf("expected 0 INSECURE_APP_SETTINGS findings for bracket-notation sessionCookie, got %d: %v", len(got), got)
	}
}
