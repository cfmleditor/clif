//go:build !wasm && !windows

package daemon

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// shortSocketDir points socketDir at a fresh directory short enough for a
// Unix socket path (macOS allows 104 bytes; t.TempDir is often longer).
func shortSocketDir(t *testing.T) string {
	t.Helper()

	// Not t.TempDir: its path is too long for a Unix socket name on macOS.
	base, err := os.MkdirTemp("/tmp", "cs") //nolint:usetesting // see above
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.RemoveAll(base) })
	t.Setenv("TMPDIR", base)
	t.Setenv("XDG_RUNTIME_DIR", base)

	dir := socketDir()
	if err := prepareSocketDir(dir); err != nil {
		t.Fatal(err)
	}

	return dir
}

func listenAt(t *testing.T, path string) {
	t.Helper()

	var lc net.ListenConfig

	ln, err := lc.Listen(context.Background(), "unix", path)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = ln.Close() })
}

// A rebuilt binary must not proxy into the daemon an older build started:
// the socket names the build, so each build reaches only its own.
func TestSocketPathNamesTheBuild(t *testing.T) {
	c := &Config{Name: "proj"}

	if c.socketPathFor("aaaa") == c.socketPathFor("bbbb") {
		t.Fatal("two builds share one socket")
	}

	if first, again := c.SocketPath(), c.SocketPath(); first != again {
		t.Fatalf("one build named two sockets: %s, %s", first, again)
	}
}

// The MCP bridge joins whatever daemon is running: this build's socket first,
// then other builds' that exist, newest first, and never another project's.
func TestRunningSocketPathsListsEveryBuild(t *testing.T) {
	dir := shortSocketDir(t)
	c := &Config{Name: "proj"}

	other := c.socketPathFor("0ther")
	legacy := filepath.Join(dir, c.socketPrefix()+".sock")
	foreign := (&Config{Name: "elsewhere"}).socketPathFor("0ther")

	listenAt(t, legacy)
	listenAt(t, other)
	listenAt(t, foreign)

	got := c.RunningSocketPaths()
	want := []string{c.SocketPath(), other, legacy}

	if !slices.Equal(got, want) {
		t.Errorf("RunningSocketPaths = %q, want %q", got, want)
	}
}

// A socket no daemon answers on is removed; a live one, of any build, is kept.
func TestPruneStaleSocketsKeepsLiveDaemons(t *testing.T) {
	shortSocketDir(t)

	c := &Config{Name: "proj"}
	live := c.socketPathFor("11ve")
	stale := c.socketPathFor("57a1")

	listenAt(t, live)

	// A socket file whose daemon is gone: bind, then drop the listener
	// without letting it unlink the name.
	var lc net.ListenConfig

	ln, err := lc.Listen(context.Background(), "unix", stale)
	if err != nil {
		t.Fatal(err)
	}

	ul, ok := ln.(*net.UnixListener)
	if !ok {
		t.Fatalf("listener is %T", ln)
	}

	ul.SetUnlinkOnClose(false)

	_ = ln.Close()

	c.PruneStaleSockets(c.SocketPath())

	if _, err := os.Lstat(live); err != nil {
		t.Errorf("live socket removed: %v", err)
	}

	if _, err := os.Lstat(stale); !os.IsNotExist(err) {
		t.Errorf("stale socket kept (err %v)", err)
	}
}
