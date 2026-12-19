//go:build unix

package frameworkapi

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func anyStub(t *testing.T) string {
	t.Helper()

	var stub string

	err := fs.WalkDir(stubs, "stubs", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && stub == "" {
			stub = p
		}

		return err
	})
	if err != nil || stub == "" {
		t.Fatal(err)
	}

	return filepath.Join(Root, filepath.FromSlash(stub[len("stubs/"):]))
}

// With no cache directory of the user's own, stubs go nowhere another user
// could have prepared.
func TestReviewStubCacheWithoutAUserCacheDir(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")

	dir := DefaultStubCacheDir()
	if dir == filepath.Join(os.TempDir(), "clif", "stubs") {
		t.Fatalf("shared, predictable directory %s", dir)
	}

	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm()&0o077 != 0 {
		t.Errorf("%s: %v, %v", dir, info, err)
	}
}

// A pipe where a stub is cached is not waited on.
func TestReviewStubCacheDoesNotReadAPipe(t *testing.T) {
	cache, p := t.TempDir(), anyStub(t)

	rel, err := filepath.Rel(Root, p)
	if err != nil {
		t.Fatal(err)
	}

	dst := filepath.Join(cache, rel)
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := syscall.Mkfifo(dst, 0o600); err != nil {
		t.Skip(err)
	}

	done := make(chan bool, 1)

	go func() {
		_, ok := MaterializeStub(p, cache)
		done <- ok
	}()

	select {
	case ok := <-done:
		if ok {
			t.Error("a pipe was taken for the stub")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("blocked reading the pipe")
	}
}
