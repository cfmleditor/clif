// Package testutil holds helpers the packages' tests share. Production code
// does not import it.
package testutil

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// Testdata is the repository's testdata directory, or a directory beneath it,
// located from this source file rather than the working directory, which is
// the package under test's.
func Testdata(sub ...string) string {
	_, file, _, _ := runtime.Caller(0)

	return filepath.Join(append([]string{filepath.Dir(file), "..", "..", "testdata"}, sub...)...)
}

// SocketDir is a fresh directory, removed when the test ends, short enough to
// hold a Unix socket: t.TempDir names a directory after the test, which
// overruns macOS's 104-byte socket path limit, so it is made under /tmp. On
// Windows, which has no /tmp, the system temp directory is short enough.
func SocketDir(t *testing.T, prefix string) string {
	t.Helper()

	base := "/tmp"
	if runtime.GOOS == "windows" {
		base = os.TempDir()
	}

	dir, err := os.MkdirTemp(base, prefix) //nolint:usetesting // see above
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	return dir
}
