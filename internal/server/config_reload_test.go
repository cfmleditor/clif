package server

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	cflog "github.com/cfmleditor/clif/internal/log"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// configReloadSession is a session configured from a .clif.json in a
// directory of its own, with a writer for that file and the event that
// reports it changed.
func configReloadSession(t *testing.T, body string, editorOptions string) (*Server, *messageConn, func(string), []protocol.FileEvent) {
	t.Helper()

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

	write(body)

	conn := &messageConn{}
	srv := NewServer(conn, cflog.NewLogger(false))
	srv.WorkspaceFolders = []string{dir}
	srv.addWorkspaceRoot(dir)
	srv.editorOptions = []byte(editorOptions)
	srv.configureSession(srv.editorConfig(protocol.LSPAny(editorOptions)))
	srv.initLinter()

	return srv, conn, write, []protocol.FileEvent{{URI: uri.File(cfgPath), Type: protocol.FileChangeTypeChanged}}
}

// A change to the config file outside its linting block restarts the server,
// which is how the rest of the config is applied; a change to linting alone
// is applied in place, as before, and asks for nothing.
func TestAConfigChangeBeyondLintingAsksForARestart(t *testing.T) {
	srv, conn, write, changed := configReloadSession(t,
		`{"mappings": {"/app": "app"}, "linting": {"enabled": true, "includes": ["MISSING_VAR"]}}`, `null`)

	restarts := 0
	srv.RequestRestart = func() bool {
		restarts++

		return true
	}

	write(`{"mappings": {"/app": "app"}, "linting": {"enabled": true, "includes": ["OUTPUT_ATTR"]}}`)
	srv.applyWatchedFileChanges(changed)

	if restarts != 0 || !slices.Equal(srv.LintIncludes, []string{"OUTPUT_ATTR"}) {
		t.Fatalf("a linting-only change: %d restarts, includes %v; want none and the new includes", restarts, srv.LintIncludes)
	}

	// Rewritten with the same settings, keys reordered: still nothing to do.
	write(`{"linting": {"includes": ["OUTPUT_ATTR"], "enabled": true}, "mappings": {"/app": "app"}}`)
	srv.applyWatchedFileChanges(changed)

	if restarts != 0 {
		t.Fatalf("an unchanged config asked for %d restarts", restarts)
	}

	write(`{"mappings": {"/app": "app", "/lib": "lib"}, "linting": {"enabled": true, "includes": ["OUTPUT_ATTR"]}}`)
	srv.applyWatchedFileChanges(changed)

	if restarts != 1 {
		t.Fatalf("a mappings change asked for %d restarts, want 1", restarts)
	}

	if len(conn.messages) != 0 {
		t.Errorf("a restart that will happen was also announced: %v", conn.messages)
	}
}

// With no restart to be had, the user is told, once per change, that one is
// needed; the linting block is still applied in place.
func TestAConfigChangeWithNoRestartIsReportedOnce(t *testing.T) {
	srv, conn, write, changed := configReloadSession(t,
		`{"formatting": {"indentWidth": 2}, "linting": {"enabled": true, "includes": ["MISSING_VAR"]}}`, `null`)

	srv.RequestRestart = func() bool { return false }

	write(`{"formatting": {"indentWidth": 4}, "linting": {"enabled": true, "includes": ["OUTPUT_ATTR"]}}`)
	srv.applyWatchedFileChanges(changed)
	srv.applyWatchedFileChanges(changed)

	if len(conn.messages) != 1 {
		t.Fatalf("the user was told %d times, want once: %v", len(conn.messages), conn.messages)
	}

	if !slices.Equal(srv.LintIncludes, []string{"OUTPUT_ATTR"}) {
		t.Errorf("linting includes %v, want the new ones applied in place", srv.LintIncludes)
	}

	write(`{"formatting": {"indentWidth": 8}, "linting": {"enabled": true, "includes": ["OUTPUT_ATTR"]}}`)
	srv.applyWatchedFileChanges(changed)

	if len(conn.messages) != 2 {
		t.Errorf("a second, different change was reported %d times in all, want twice", len(conn.messages))
	}

	// RequestRestart unset (no supervisor) is the same as one declined.
	srv.RequestRestart = nil

	write(`{"formatting": {"indentWidth": 3}, "linting": {"enabled": true, "includes": ["OUTPUT_ATTR"]}}`)
	srv.applyWatchedFileChanges(changed)

	if len(conn.messages) != 3 {
		t.Errorf("with no supervisor, a change was reported %d times in all, want three", len(conn.messages))
	}
}

// The editor's initializationOptions are part of what the file is compared
// against: a file that now repeats a setting the editor already sends changes
// nothing the session runs with, and does not restart it.
func TestAConfigKeyMergesTheEditorsOptions(t *testing.T) {
	srv, _, write, changed := configReloadSession(t, `{}`, `{"mappings": {"/app": "app"}}`)

	restarts := 0
	srv.RequestRestart = func() bool {
		restarts++

		return true
	}

	write(`{"mappings": {"/app": "app"}}`)
	srv.applyWatchedFileChanges(changed)

	if restarts != 0 {
		t.Errorf("a file repeating the editor's mapping asked for %d restarts", restarts)
	}

	write(`{"mappings": {"/app": "other"}}`)
	srv.applyWatchedFileChanges(changed)

	if restarts != 1 {
		t.Errorf("a file overriding the editor's mapping asked for %d restarts, want 1", restarts)
	}
}
