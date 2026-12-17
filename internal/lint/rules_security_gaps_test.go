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
	runner.SetResolver(WorkspaceResolver(nil, []string{dir}))

	run, err := runner.Lint(context.Background(), []string{childPath})
	if err != nil {
		t.Fatal(err)
	}

	if len(run.Issues) != 0 {
		t.Fatalf("expected 0 findings when parent BaseApp.cfc sets sessionCookie, got %+v", run.Issues)
	}
}
