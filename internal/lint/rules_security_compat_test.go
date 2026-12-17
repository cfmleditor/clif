package lint

import (
	"context"
	"testing"

	"github.com/cfmleditor/clif/internal/lint/report"
)

func TestExtraSecurityAndCompatRules_OptInByDefault(t *testing.T) {
	src := `<cffile action="upload" filefield="f" destination="#expandPath('/uploads')#" strict="false">
<cfinclude template="#url.page#">
<cfhttp url="#form.endpoint#" password="superSecretValue123">
<cfcookie name="sid" value="abc">
<cfajaxproxy cfc="app.Api">
<cfscript>
x = evaluate(form.expr);
e = encrypt(val, key, "DES");
h = hash(val);
d = dateFormat(now(), "YYYY-MM-DD");
xml = xmlParse(form.payload);
apiKey = "sk-live-9876543210";
ok = parameterExists(url.id);
</cfscript>
`
	appSrc := `component {
	this.sessionCookie.httpOnly = false;
	this.sessionCookie.secure = false;
	this.scriptProtect = "none";
	this.searchImplicitScopes = true;
	this.clientManagement = true;
}
`
	runner := NewNativeRunner(DefaultRegistry, "", "test")

	run, err := runner.LintContent(context.Background(), []report.Source{
		{Path: "page.cfm", Content: []byte(src)},
		{Path: "Application.cfc", Content: []byte(appSrc)},
	})
	if err != nil {
		t.Fatalf("LintContent: %v", err)
	}

	optInCodes := map[string]bool{
		"INSECURE_FILE_UPLOAD":      true,
		"UNSAFE_DYNAMIC_EVAL":       true,
		"SSRF_CFHTTP":               true,
		"INSECURE_COOKIE":           true,
		"WEAK_ENCRYPTION":           true,
		"INSECURE_APP_SETTINGS":     true,
		"UNSAFE_XML_PARSE":          true,
		"HARDCODED_SECRET":          true,
		"DATEFORMAT_UPPERCASE_D":    true,
		"IMPLICIT_CRYPTO_ALGORITHM": true,
		"DEPRECATED_CFML_FEATURE":   true,
	}

	for i := range run.Issues {
		if optInCodes[run.Issues[i].ID] {
			t.Errorf("opt-in security/compat rule %s should not fire by default", run.Issues[i].ID)
		}
	}
}

func TestSecurityRule_InsecureFileUpload(t *testing.T) {
	src := `<cffile action="upload" filefield="f" destination="#expandPath('/uploads')#" strict="false">
<cffile action="upload" filefield="f" destination="#getTempDirectory()#" accept="image/png,image/jpeg" strict="true">
<cffile action="read" file="/tmp/a.txt" variable="v">
<cfscript>
fileUpload(expandPath("/uploads"), "f", "*", "makeunique", false);
fileUpload(getTempDirectory(), "f", "application/pdf", "makeunique", true);
fileUploadAll(getTempDirectory(), "image/png", "makeunique", false);
</cfscript>
`

	got := runSecurityRule(t, "INSECURE_FILE_UPLOAD", "upload.cfm", src)
	// Tag: missing accept + strict="false" + expandPath (3).
	// Script: fileUpload (expandPath + wildcard accept + strict=false = 3) + fileUploadAll (strict=false = 1).
	// Safe tag + safe script + read action: 0.
	if len(got) != 7 {
		t.Fatalf("expected 7 INSECURE_FILE_UPLOAD findings, got %d: %v", len(got), got)
	}
}

func TestSecurityRule_UnsafeDynamicEval(t *testing.T) {
	src := `<cfinclude template="#url.view#">
<cfinclude template="views/header.cfm">
<cfset x = evaluate(form.expr) />
<cfscript>
a = evaluate(dynVar);
b = evaluate("1 + 1");
c = iif(cond, url.yesExpr, DE("no"));
d = iif(cond, DE("yes"), DE("no"));
include url.partial;
include "views/footer.cfm";
var include = url.flag;
cfg = { include: url.flag };
foo(include = url.flag);
</cfscript>
`

	got := runSecurityRule(t, "UNSAFE_DYNAMIC_EVAL", "eval.cfm", src)
	// cfinclude url.view (1) + cfset evaluate(form.expr) (1) + evaluate(dynVar) (1) + iif(..., url.yesExpr, ...) (1) + script include url.partial (1) = 5.
	if len(got) != 5 {
		t.Fatalf("expected 5 UNSAFE_DYNAMIC_EVAL findings, got %d: %v", len(got), got)
	}
}

func TestSecurityRule_SSRFCHttp(t *testing.T) {
	src := `<cfhttp url="#url.callback#" method="get">
<cfhttp url="https://api.example.com/status" method="get">
<cfscript>
cfhttp(url = form.webhook, method = "POST");
cfhttp(url = "https://api.example.com/health", method = "GET");
</cfscript>
`

	got := runSecurityRule(t, "SSRF_CFHTTP", "proxy.cfm", src)
	if len(got) != 2 {
		t.Fatalf("expected 2 SSRF_CFHTTP findings, got %d: %v", len(got), got)
	}
}

func TestSecurityRule_InsecureCookie(t *testing.T) {
	src := `<cfcookie name="a" value="1">
<cfcookie name="b" value="1" httpOnly="true" secure="false" sameSite="Lax">
<cfcookie name="c" value="1" httpOnly="true" secure="true" sameSite="Lax">
<cfcookie name="d" expires="now">
`

	got := runSecurityRule(t, "INSECURE_COOKIE", "auth.cfm", src)
	// a: missing httpOnly + missing secure + missing sameSite (3); b: secure="false" (1); c: safe (0); d: expires="now" (0).
	if len(got) != 4 {
		t.Fatalf("expected 4 INSECURE_COOKIE findings, got %d: %v", len(got), got)
	}
}

func TestSecurityRule_WeakEncryption(t *testing.T) {
	src := `<cfscript>
a = encrypt(val, key, "CFMX_COMPAT");
b = decrypt(val, key, "DES");
c = encrypt(val, key, "AES/ECB/PKCS5Padding");
d = generateSecretKey("RC4");
ok1 = encrypt(val, key, "AES/GCM/NoPadding");
ok2 = decrypt(val, key, "AES/CBC/PKCS5Padding");
ok3 = generateSecretKey("AES");
</cfscript>
`

	got := runSecurityRule(t, "WEAK_ENCRYPTION", "Crypto.cfc", src)
	if len(got) != 4 {
		t.Fatalf("expected 4 WEAK_ENCRYPTION findings, got %d: %v", len(got), got)
	}
}

func TestSecurityRule_InsecureAppSettings(t *testing.T) {
	badApp := `component {
	this.sessionCookie.httpOnly = false;
	this.sessionCookie.secure = false;
	this.scriptProtect = "none";
	this.searchImplicitScopes = true;
	this.clientManagement = true;
}
`
	goodApp := `component {
	this.sessionCookie.httpOnly = true;
	this.sessionCookie.secure = true;
	this.scriptProtect = "all";
	this.searchImplicitScopes = false;
	this.clientManagement = false;
}
`

	if got := runSecurityRule(t, "INSECURE_APP_SETTINGS", "Application.cfc", badApp); len(got) != 5 {
		t.Fatalf("expected 5 INSECURE_APP_SETTINGS findings, got %d: %v", len(got), got)
	}

	structApp := `component {
	this.sessionCookie = { "httpOnly": false, 'secure' = false };
}
`
	if got := runSecurityRule(t, "INSECURE_APP_SETTINGS", "Application.cfc", structApp); len(got) != 2 {
		t.Fatalf("expected 2 INSECURE_APP_SETTINGS findings for struct literal, got %d: %v", len(got), got)
	}

	if got := runSecurityRule(t, "INSECURE_APP_SETTINGS", "Application.cfc", goodApp); len(got) != 0 {
		t.Fatalf("expected 0 findings for secure Application.cfc, got %d: %v", len(got), got)
	}

	// Non-Application.cfc files should not trigger INSECURE_APP_SETTINGS.
	if got := runSecurityRule(t, "INSECURE_APP_SETTINGS", "Other.cfc", badApp); len(got) != 0 {
		t.Fatalf("expected 0 findings for non-Application.cfc, got %d: %v", len(got), got)
	}
}

func TestSecurityRule_UnsafeXMLParse(t *testing.T) {
	bad := `<cfscript>
doc = xmlParse(form.xmlBody);
body = xmlParse(getHttpRequestData().content);
dbf = createObject("java", "javax.xml.parsers.DocumentBuilderFactory").newInstance();
safe = xmlParse(localXmlString);
</cfscript>
`
	guardedJava := `<cfscript>
dbf = createObject("java", "javax.xml.parsers.DocumentBuilderFactory").newInstance();
dbf.setFeature("http://apache.org/xml/features/disallow-doctype-decl", true);
</cfscript>
`

	if got := runSecurityRule(t, "UNSAFE_XML_PARSE", "XmlUtil.cfc", bad); len(got) != 3 {
		t.Fatalf("expected 3 UNSAFE_XML_PARSE findings, got %d: %v", len(got), got)
	}

	if got := runSecurityRule(t, "UNSAFE_XML_PARSE", "XmlSafe.cfc", guardedJava); len(got) != 0 {
		t.Fatalf("expected 0 findings when disallow-doctype-decl is set, got %d: %v", len(got), got)
	}
}

func TestSecurityRule_HardcodedSecret(t *testing.T) {
	src := `<cfhttp url="https://api.example.com" username="svc" password="realProdPassword99">
<cfhttp url="https://api.example.com" username="svc" password="#server.system.environment.API_PASS#">
<cfscript>
variables.apiKey = "sk-prod-abcdef123456";
variables.dbPassword = "password";
variables.masked = "********";
variables.envSecret = getEnv("SECRET");
</cfscript>
`

	if got := runSecurityRule(t, "HARDCODED_SECRET", "Client.cfc", src); len(got) != 2 {
		t.Fatalf("expected 2 HARDCODED_SECRET findings, got %d: %v", len(got), got)
	}

	// Test/spec files are skipped so fixture credentials don't produce noise.
	if got := runSecurityRule(t, "HARDCODED_SECRET", "ClientTest.cfc", src); len(got) != 0 {
		t.Fatalf("expected 0 HARDCODED_SECRET findings in *Test.cfc, got %d: %v", len(got), got)
	}
}

func TestCompatRule_DateFormatUppercaseD(t *testing.T) {
	src := `<cfset a = dateFormat(now(), "YYYY-MM-DD") />
<cfoutput>#dateTimeFormat(now(), "DD-mmm-yyyy")#</cfoutput>
<cfscript>
b = dateTimeFormat(dt, "DD/MM/YYYY HH:nn:ss");
c = dt.dateFormat("DD-mmm-yyyy");
ok1 = dateFormat(now(), "yyyy-mm-dd");
ok2 = dateTimeFormat(dt, "'Date:' yyyy-mm-dd");
ok3 = dateFormat(now(), "medium");
</cfscript>
`

	got := runSecurityRule(t, "DATEFORMAT_UPPERCASE_D", "Dates.cfc", src)
	if len(got) != 4 {
		t.Fatalf("expected 4 DATEFORMAT_UPPERCASE_D findings, got %d: %v", len(got), got)
	}
}

func TestCompatRule_ImplicitCryptoAlgorithm(t *testing.T) {
	src := `<cfscript>
h1 = hash(pwd);
h2 = hash(pwd, "SHA-256");
e1 = encrypt(val, key);
e2 = encrypt(val, key, "AES/GCM/NoPadding");
d1 = decrypt(val, key);
d2 = decrypt(val, key, "AES/CBC/PKCS5Padding");
</cfscript>
`

	got := runSecurityRule(t, "IMPLICIT_CRYPTO_ALGORITHM", "Crypto.cfc", src)
	if len(got) != 3 {
		t.Fatalf("expected 3 IMPLICIT_CRYPTO_ALGORITHM findings, got %d: %v", len(got), got)
	}
}

func TestCompatRule_DeprecatedCFMLFeature(t *testing.T) {
	src := `<cfajaxproxy cfc="model.Api">
<cfwindow name="w">hi</cfwindow>
<cfif parameterExists(url.id) AND isDefined("form.name")>
	<cfset p = getTemplatePath() />
</cfif>
<cfscript>
ok = structKeyExists(url, "id");
</cfscript>
`

	got := runSecurityRule(t, "DEPRECATED_CFML_FEATURE", "legacy.cfm", src)
	// cfajaxproxy + cfwindow + parameterExists + isDefined + getTemplatePath = 5.
	if len(got) != 5 {
		t.Fatalf("expected 5 DEPRECATED_CFML_FEATURE findings, got %d: %v", len(got), got)
	}
}
