package lint

import (
	"context"
	"testing"

	"github.com/cfmleditor/clif/internal/lint/report"
)

func runSecurityRule(t *testing.T, code, filename, src string) []string {
	t.Helper()

	runner := NewNativeRunner(DefaultRegistry, "", "test")
	runner.SetConfigOverrides(ConfigOverrides{
		Includes: []string{code},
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

func TestSecurityRules_OptInByDefault(t *testing.T) {
	src := `<cfoutput>#url.name#</cfoutput>
<cflocation url="#url.next#">
<cfexecute name="ls" arguments="#form.dir#">
<cffile action="read" file="#url.file#" variable="x">
<cfscript>
h = hash(pwd, "MD5");
</cfscript>
`
	runner := NewNativeRunner(DefaultRegistry, "", "test")

	run, err := runner.LintContent(context.Background(), []report.Source{{Path: "page.cfm", Content: []byte(src)}})
	if err != nil {
		t.Fatalf("LintContent: %v", err)
	}

	optInCodes := map[string]bool{
		"XSS_UNESCAPED_OUTPUT":        true,
		"XSS_WRONG_ENCODING_CONTEXT":  true,
		"LEGACY_XSS_ENCODER":          true,
		"OPEN_REDIRECT_CFLOCATION":    true,
		"COMMAND_INJECTION_CFEXECUTE": true,
		"PATH_TRAVERSAL_FILE_OP":      true,
		"WEAK_CRYPTO_HASH":            true,
		"SSRF_CFHTTP":                 true,
		"SSRF_CFHTTP_ARG":             true,
		"INSECURE_APP_SETTINGS":       true,
		"INSECURE_COOKIE":             true,
		"HARDCODED_PERMISSION":        true,
		"SECRET_IN_FORM_VALUE":        true,
		"WINDOW_OPEN_NO_NOOPENER":     true,
		"CSRF_MISSING_TOKEN":          true,
		"CSRF_MISSING_FORM_TOKEN":     true,
	}

	registered := make(map[string]Rule)
	for _, r := range DefaultRegistry.Rules() {
		registered[r.Code] = r
	}

	for code := range optInCodes {
		r, ok := registered[code]
		if !ok {
			t.Errorf("security rule %s not registered in DefaultRegistry", code)
		} else if !r.OptIn {
			t.Errorf("security rule %s must be OptIn: true", code)
		}
	}

	for i := range run.Issues {
		if optInCodes[run.Issues[i].ID] {
			t.Errorf("opt-in security rule %s should not fire by default", run.Issues[i].ID)
		}
	}
}

func TestSecurityRule_XSSUnescapedOutput(t *testing.T) {
	bad := `<cfoutput>Hello #url.name# and #encodeForHTML(form.safe)#</cfoutput>
<cfscript>
writeOutput(form.comment);
writeOutput(encodeForHTML(url.ok));
</cfscript>
`

	got := runSecurityRule(t, "XSS_UNESCAPED_OUTPUT", "view.cfm", bad)
	if len(got) != 2 {
		t.Fatalf("expected 2 XSS findings, got %d: %v", len(got), got)
	}
}

func TestSecurityRule_OpenRedirectCFLocation(t *testing.T) {
	src := `<cflocation url="#url.returnTo#" addtoken="false">
<cflocation url="/dashboard" addtoken="false">
<cfscript>
location(form.redirectUrl, false);
location("/home", false);
</cfscript>
`

	got := runSecurityRule(t, "OPEN_REDIRECT_CFLOCATION", "redirect.cfm", src)
	if len(got) != 2 {
		t.Fatalf("expected 2 open redirect findings, got %d: %v", len(got), got)
	}
}

func TestSecurityRule_CommandInjectionCFExecute(t *testing.T) {
	src := `<cfexecute name="/usr/bin/convert" arguments="#form.opts#" />
<cfexecute name="/usr/bin/date" arguments="+%Y" />
`

	got := runSecurityRule(t, "COMMAND_INJECTION_CFEXECUTE", "exec.cfm", src)
	if len(got) != 1 {
		t.Fatalf("expected 1 command injection finding, got %d: %v", len(got), got)
	}
}

func TestSecurityRule_PathTraversalFileOp(t *testing.T) {
	src := `<cffile action="read" file="/uploads/#url.filename#" variable="data">
<cffile action="read" file="/uploads/#getFileFromPath(url.filename)#" variable="safe">
<cfinclude template="views/#form.page#.cfm">
<cfscript>
x = fileRead("/data/" & url.id);
y = fileRead("/data/" & getFileFromPath(url.id));
</cfscript>
`

	got := runSecurityRule(t, "PATH_TRAVERSAL_FILE_OP", "files.cfm", src)
	if len(got) != 3 {
		t.Fatalf("expected 3 path traversal findings, got %d: %v", len(got), got)
	}
}

func TestSecurityRule_WeakCryptoHash(t *testing.T) {
	src := `component {
	function run(string pwd, string key) {
		var a = hash(pwd, "MD5");
		var b = hash(pwd, "SHA-1");
		var c = hash(pwd, "SHA-256");
		var d = encrypt(pwd, key, "CFMX_COMPAT");
		var e = encrypt(pwd, key, "AES/GCM/NoPadding");
		return c;
	}
}
`

	got := runSecurityRule(t, "WEAK_CRYPTO_HASH", "Crypto.cfc", src)
	if len(got) != 3 {
		t.Fatalf("expected 3 weak crypto findings (MD5, SHA-1, CFMX_COMPAT), got %d: %v", len(got), got)
	}
}
