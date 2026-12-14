package server

import (
	"context"
	"encoding/json/v2"
	"slices"
	"sync"
	"testing"
	"time"

	cflog "github.com/cfmleditor/clif/internal/log"
	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// The clif settings are the settings' "clif" object, for an editor that sends
// every server's together, or the settings themselves. Settings that are not
// an object are none given (the editor would have the server ask); an empty
// object or section is settings cleared.
func TestEditorSettingsAreTheClifSection(t *testing.T) {
	for _, c := range []struct {
		params, want string
		present      bool
	}{
		{`{"settings":{"clif":{"formatting":{"indentWidth":2}},"other":{"x":1}}}`, `{"formatting":{"indentWidth":2}}`, true},
		{`{"settings":{ "formatting": {"indentWidth": 2} }}`, `{"formatting":{"indentWidth":2}}`, true},
		{`{"settings":{}}`, ``, true},
		{`{"settings":{"clif":{}}}`, ``, true},
		{`{"settings":{"clif":null}}`, ``, true},
		{`{"settings":{"clif":3}}`, ``, false},
		{`{"settings":null}`, ``, false},
		{`{"settings":[1]}`, ``, false},
		{`{}`, ``, false},
		{`not json`, ``, false},
	} {
		got, present := editorSettingsOf([]byte(c.params))
		if string(got) != c.want || present != c.present {
			t.Errorf("%s: %q present %v, want %q present %v", c.params, got, present, c.want, c.present)
		}
	}
}

func didChangeConfiguration(t *testing.T, srv *Server, settings string) {
	t.Helper()

	if _, err := srv.handleDidChangeConfiguration(context.Background(), mustJSON(t, map[string]any{"settings": rawJSON(settings)})); err != nil {
		t.Fatal(err)
	}
}

type rawJSON string

func (r rawJSON) MarshalJSON() ([]byte, error) { return []byte(r), nil }

// The editor's settings go under .clif.json and over initializationOptions,
// and are applied as a change to the file is: linting in place, the rest by a
// restart, and settings that change nothing not at all.
func TestEditorSettingsAreAppliedAsTheConfigFileIs(t *testing.T) {
	srv, _, _, _ := configReloadSession(t,
		`{"mappings": {"/app": "app"}, "linting": {"enabled": true, "includes": ["MISSING_VAR"]}}`,
		`{"formatting": {"indentWidth": 4}}`)

	// A restart stands for a new server, which starts with the key of the
	// configuration as it now stands.
	restarts := 0
	srv.RequestRestart = func() bool {
		restarts++
		srv.configKey = srv.sessionConfigKey(srv.readConfigFile(srv.lintConfigPath))

		return true
	}

	apply := func(settings string) {
		t.Helper()

		srv.initialized = false // stored, not applied: the test applies it
		didChangeConfiguration(t, srv, settings)
		srv.applyEditorSettings(context.Background())
	}

	// What initializationOptions already said, and what the file overrides,
	// change nothing.
	apply(`{"clif":{"formatting":{"indentWidth":4}}}`)
	apply(`{"clif":{"mappings":{"/app":"elsewhere"}}}`)

	if restarts != 0 {
		t.Fatalf("settings the session already runs with asked for %d restarts", restarts)
	}

	// The file says nothing of formatting: a setting there is a change.
	apply(`{"clif":{"formatting":{"indentWidth":2}}}`)

	if restarts != 1 {
		t.Fatalf("a formatting setting asked for %d restarts, want 1", restarts)
	}

	// Linting the file leaves alone is applied in place.
	apply(`{"clif":{"formatting":{"indentWidth":2},"linting":{"minSeverity":"WARNING"}}}`)

	if restarts != 1 || srv.LintMinSeverity != "WARNING" || !slices.Equal(srv.LintIncludes, []string{"MISSING_VAR"}) {
		t.Fatalf("a linting setting: %d restarts, minSeverity %q, includes %v; want 1, WARNING and the file's", restarts, srv.LintMinSeverity, srv.LintIncludes)
	}
}

// A server the supervisor restarted is given the editor's settings in the
// initialize it replays, so the replayed didChangeConfiguration that follows
// is no change, and does not restart it again.
func TestAReplayedInitializeIsConfiguredFromTheSettings(t *testing.T) {
	dir := t.TempDir()

	srv := NewServer(&messageConn{}, cflog.NewLogger(false))

	restarts := 0
	srv.RequestRestart = func() bool {
		restarts++

		return true
	}

	settings := `{"settings":{"clif":{"formatting":{"indentWidth":2}}}}`
	params := `{"processId":1,"rootUri":"` + string(uri.File(dir)) + `","capabilities":{},"clifSettings":` + settings + `}`

	if _, err := srv.handleInitialize(context.Background(), []byte(params)); err != nil {
		t.Fatal(err)
	}

	if got := srv.Formatting.IndentWidth; got != 2 {
		t.Fatalf("indentWidth %d, want the settings' 2", got)
	}

	if _, err := srv.handleDidChangeConfiguration(context.Background(), []byte(settings)); err != nil {
		t.Fatal(err)
	}

	srv.applyEditorSettings(context.Background())

	if restarts != 0 {
		t.Fatalf("the replayed settings asked for %d restarts", restarts)
	}
}

// A session with no config file resolved its linting against the workspace
// root at initialize, which an in-place reload cannot repeat: there a change
// to linting restarts as any other does.
func TestWithNoConfigFileALintingSettingRestarts(t *testing.T) {
	dir := t.TempDir()

	srv := NewServer(&messageConn{}, cflog.NewLogger(false))
	srv.WorkspaceFolders = []string{dir}
	srv.addWorkspaceRoot(dir)
	srv.editorOptions = []byte(`{"linting":{"enabled":true}}`)
	srv.configureSession(srv.editorConfig(protocol.LSPAny(srv.editorOptions)))

	if srv.lintConfigPath != "" {
		t.Skipf("a config file above the test's directory governs it: %s", srv.lintConfigPath)
	}

	restarts := 0
	srv.RequestRestart = func() bool {
		restarts++

		return true
	}

	didChangeConfiguration(t, srv, `{"linting":{"enabled":true}}`)
	srv.applyEditorSettings(context.Background())

	if restarts != 0 {
		t.Fatalf("settings the session runs with asked for %d restarts", restarts)
	}

	didChangeConfiguration(t, srv, `{"linting":{"enabled":true,"minSeverity":"ERROR"}}`)
	srv.applyEditorSettings(context.Background())

	if restarts != 1 {
		t.Fatalf("a linting setting asked for %d restarts, want 1", restarts)
	}
}

// settingsConn answers workspace/configuration with answer, and counts the
// requests.
type settingsConn struct {
	messageConn

	mu     sync.Mutex
	answer string
	asked  int
}

func (c *settingsConn) Call(_ context.Context, method string, _, result any) (jsonrpc2.ID, error) {
	if method != protocol.MethodWorkspaceConfiguration {
		return jsonrpc2.ID{}, nil
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	c.asked++

	return jsonrpc2.ID{}, json.Unmarshal([]byte(c.answer), result)
}

func (c *settingsConn) set(answer string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.answer = answer
}

func (c *settingsConn) requests() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.asked
}

// An editor that gives its settings only when asked (VS Code's client) is
// asked, and its answer is applied as settings it sent would be: a change
// restarts, the same answer again does not, and a null section clears them.
// A didChangeConfiguration that carries no settings is the cue to ask again.
func TestSettingsTheServerAsksForAreApplied(t *testing.T) {
	srv, _, _, _ := configReloadSession(t, `{"mappings": {"/app": "app"}}`, `null`)

	conn := &settingsConn{answer: `[{"formatting":{"indentWidth":2}}]`}
	srv.conn = conn
	srv.clientConfiguration = true
	srv.initialized = true

	restarts := 0
	srv.RequestRestart = func() bool {
		restarts++
		srv.configKey = srv.sessionConfigKey(srv.readConfigFile(srv.lintConfigPath))

		return true
	}

	ctx := context.Background()

	srv.pullSettings(ctx)

	if restarts != 1 {
		t.Fatalf("a setting given when asked: %d restarts, want 1", restarts)
	}

	srv.pullSettings(ctx)

	if restarts != 1 {
		t.Fatalf("the same answer again asked for %d restarts, want still 1", restarts)
	}

	conn.set(`[null]`)
	srv.pullSettings(ctx)

	if restarts != 2 {
		t.Fatalf("settings cleared: %d restarts, want 2", restarts)
	}

	// Told the settings changed, with none in the notification: it asks.
	before := conn.requests()

	didChangeConfiguration(t, srv, `null`)

	for deadline := time.Now().Add(5 * time.Second); conn.requests() == before; {
		if time.Now().After(deadline) {
			t.Fatal("a didChangeConfiguration with no settings did not ask for them")
		}

		time.Sleep(10 * time.Millisecond)
	}

	// A client that does not answer workspace/configuration is not asked.
	srv.clientConfiguration = false
	before = conn.requests()

	srv.pullSettings(ctx)

	if conn.requests() != before {
		t.Fatal("a client without workspace/configuration was asked")
	}
}

// A null notification carried into a replayed initialize keeps what the
// server asked for since: only a notification that carries settings, or an
// answer to the server's own request, changes them.
func TestANotificationWithNoSettingsKeepsWhatWasAskedFor(t *testing.T) {
	srv := NewServer(&messageConn{}, cflog.NewLogger(false))
	srv.setEditorSettings([]byte(`{"formatting":{"indentWidth":2}}`))
	srv.initialized = false

	didChangeConfiguration(t, srv, `null`)

	if got := string(srv.editorSettings); got != `{"formatting":{"indentWidth":2}}` {
		t.Fatalf("settings after a notification with none: %s", got)
	}
}
