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

	write(`{"linting": {"enabled": false}}`)
	srv.applyWatchedFileChanges(changed)

	if srv.Linting || srv.linter != nil {
		t.Errorf("linting switched off: Linting %v, linter %v", srv.Linting, srv.linter)
	}
}
