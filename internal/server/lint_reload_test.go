package server

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// An edit to the linting block of the session's config takes effect without
// restarting the server: the linter is rebuilt from the new settings.
func TestLintConfigReloadsWhenTheConfigFileChanges(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	cfgPath := filepath.Join(dir, ".clif.json")
	write := func(body string) {
		t.Helper()

		if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write(`{"linting": {"enabled": true, "includes": ["MISSING_VAR"]}}`)

	srv := newTestServer()
	srv.WorkspaceFolders = []string{dir}
	srv.addWorkspaceRoot(dir)
	srv.configureSession(nil)
	srv.initLinter()

	if !slices.Equal(srv.LintIncludes, []string{"MISSING_VAR"}) || srv.linter == nil {
		t.Fatalf("initial includes %v, linter %v: the config was not applied", srv.LintIncludes, srv.linter)
	}

	before := srv.linter
	changed := []protocol.FileEvent{{URI: uri.File(cfgPath), Type: protocol.FileChangeTypeChanged}}

	write(`{"linting": {"enabled": true, "includes": ["OUTPUT_ATTR"], "rules": {"MISSING_VAR": "off"}}}`)
	srv.applyWatchedFileChanges(changed)

	if !slices.Equal(srv.LintIncludes, []string{"OUTPUT_ATTR"}) || srv.LintRules["MISSING_VAR"] != "off" {
		t.Errorf("after the edit: includes %v, rules %v", srv.LintIncludes, srv.LintRules)
	}

	if srv.linter == nil || srv.linter == before {
		t.Error("the linter was not rebuilt")
	}

	// An unchanged linting block (another key edited) leaves the linter alone.
	rebuilt := srv.linter

	write(`{"debug": false, "linting": {"enabled": true, "includes": ["OUTPUT_ATTR"], "rules": {"MISSING_VAR": "off"}}}`)
	srv.applyWatchedFileChanges(changed)

	if srv.linter != rebuilt {
		t.Error("the linter was rebuilt although linting did not change")
	}

	// An engine lint does not know leaves no linter, so nothing it found before
	// may stay on screen.
	page := uri.File(filepath.Join(dir, "page.cfm"))

	srv.mu.Lock()
	srv.documents[page] = "<cfset x = 1>"
	srv.mu.Unlock()
	srv.setDiagnostics(t.Context(), page, sourceLint, []protocol.Diagnostic{{}})

	write(`{"linting": {"enabled": true, "engine": "natve"}}`)
	srv.applyWatchedFileChanges(changed)

	if left := srv.storeDiagnostics(page, "test", nil).Diagnostics; srv.linter != nil || len(left) > 0 {
		t.Errorf("an unknown engine: linter %v, findings left %v", srv.linter, left)
	}

	write(`{"linting": {"enabled": false}}`)
	srv.applyWatchedFileChanges(changed)

	if srv.Linting || srv.linter != nil {
		t.Errorf("linting switched off: Linting %v, linter %v", srv.Linting, srv.linter)
	}
}

// A linting.includes that differs from a folder's .cflintrc is reported once
// per .cflintrc, and checked again after the lint config changes.
func TestIncludesShadowWarnedOncePerCFLintRC(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	rc := filepath.Join(dir, "sub", ".cflintrc")
	if err := os.MkdirAll(filepath.Dir(rc), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(rc, []byte(`{"inheritParent": false, "includes": [{"code": "MISSING_VAR"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	srv := newTestServer()
	srv.LintIncludes = []string{"MISSING_VAR", "OUTPUT_ATTR"}

	srv.warnIncludesShadow(t.Context(), filepath.Join(dir, "sub", "a.cfc"))
	srv.warnIncludesShadow(t.Context(), filepath.Join(dir, "sub", "b.cfc"))

	if !srv.shadowWarned[rc] || len(srv.shadowWarned) != 1 {
		t.Fatalf("shadowWarned = %v, want only %s", srv.shadowWarned, rc)
	}

	srv.LintIncludes = []string{"MISSING_VAR"}
	srv.shadowChecked, srv.shadowWarned = nil, nil // what reloadLintConfig does

	srv.warnIncludesShadow(t.Context(), filepath.Join(dir, "sub", "a.cfc"))

	if len(srv.shadowWarned) != 0 {
		t.Errorf("lists now match, but warned about %v", srv.shadowWarned)
	}
}

// A panic while one open file is linted again costs that file its scan, not
// every editor its server.
func TestRelintSurvivesAPanic(t *testing.T) {
	uris := []uri.URI{uri.File("/a.cfc"), uri.File("/b.cfc"), uri.File("/c.cfc"), uri.File("/d.cfc"), uri.File("/e.cfc"), uri.File("/f.cfc")}
	scanned := make(chan uri.URI, len(uris))

	newTestServer().relint(uris, func(u uri.URI) {
		if u == uris[0] {
			panic("boom")
		}

		scanned <- u
	})

	if len(scanned) != len(uris)-1 {
		t.Errorf("%d files were linted, want %d", len(scanned), len(uris)-1)
	}
}
