//go:build !wasip1

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// daemonProject is a project of its own daemon, and the environment that keeps
// its socket out of the user's directories. Not t.TempDir: a socket's path has
// a short limit, and that directory's name holds the test's.
func daemonProject(t *testing.T) (dir string, env []string) {
	t.Helper()

	base, err := os.MkdirTemp("", "clif") //nolint:usetesting // t.TempDir is too long a path for a socket on macOS
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.RemoveAll(base) })

	dir, run := filepath.Join(base, "p"), filepath.Join(base, "r")
	for _, d := range []string{dir, run} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	for name, text := range map[string]string{
		".clif.json": `{"workspaceName": "two-editors"}`,
		"A.cfc":      "component { function hi() {} }",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return dir, []string{"XDG_RUNTIME_DIR=" + run, "LOCALAPPDATA=" + run, "TMPDIR=" + run}
}

// The first editor on a project hosts the daemon the later ones join. Closing it
// ends its session and says so by closing its output, which is what keeps the
// supervisor from killing the daemon under the others.
func TestClosingTheFirstEditorKeepsTheDaemonForTheSecond(t *testing.T) {
	dir, env := daemonProject(t)

	// Run as the server a supervisor starts, so its output is seen directly.
	first := startLSPWith(t, dir, append(env, supervisedEnv+"=1")...)
	first.initialize(dir, false, nil)

	second := startLSPWith(t, dir, append(env, supervisedEnv+"=1")...)
	second.initialize(dir, false, nil)

	_ = first.stdin.Close()

	select {
	case <-first.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the daemon did not close its output when its own editor closed")
	}

	if first.cmd.ProcessState != nil {
		t.Fatal("the daemon ended with its first editor")
	}

	var symbols []struct {
		Name string `json:"name"`
	}

	// Longer than the daemon waits for a new editor once its last has gone.
	for end := time.Now().Add(2500 * time.Millisecond); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		second.result("workspace/symbol", map[string]any{"query": "hi"}, &symbols)
	}

	if len(symbols) != 1 || symbols[0].Name != "hi" {
		t.Fatalf("the second editor sees %v, want hi", symbols)
	}
}
