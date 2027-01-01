//go:build !wasm && !windows

package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/flock"
	"github.com/cfmleditor/clif/internal/testutil"
)

func TestBindUnixSocketDoesNotRemoveSocketWhenLockHeld(t *testing.T) {
	t.Parallel()

	dir := testutil.SocketDir(t, "r3")
	sock := filepath.Join(dir, "d.sock")
	lockPath := sock + ".lock"

	// Create a placeholder file at sock and hold the bind lock.
	if err := os.WriteFile(sock, []byte("marker"), 0o600); err != nil {
		t.Fatal(err)
	}

	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lockFile.Close() }()

	ok, err := flock.TryLock(lockFile)
	if err != nil {
		t.Skipf("flock unsupported: %v", err)
	}

	if !ok {
		t.Fatal("failed to acquire test lock")
	}

	defer flock.Unlock(lockFile)

	ln, bindErr := bindUnixSocket(context.Background(), sock)
	if ln != nil {
		_ = ln.Close()

		t.Fatal("expected bindUnixSocket to fail while lock is held")
	}

	if bindErr == nil || !strings.Contains(bindErr.Error(), "bind lock") {
		t.Fatalf("bindUnixSocket error = %v, want bind lock error", bindErr)
	}

	// The existing file at sock must NOT have been removed.
	if _, err := os.Stat(sock); err != nil {
		t.Fatalf("socket path was removed despite held bind lock: %v", err)
	}
}
