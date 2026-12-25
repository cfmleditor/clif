//go:build unix

package confine

import (
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
)

const limitedDirEnv = "CLIF_TEST_LIMITED_DIR"

// The old report outlives a new one that does not fit. A file size limit
// stands in for a full disk; it covers the whole process, so the writes are
// made in a child.
func TestAReportThatCannotBeWrittenKeepsTheOldOne(t *testing.T) {
	if dir := os.Getenv(limitedDirEnv); dir != "" {
		writePastTheLimit(t, dir)

		return
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "known.txt")

	const old = "the old report\n"

	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}

	child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$")

	child.Env = append(os.Environ(), limitedDirEnv+"="+dir)

	if out, err := child.CombinedOutput(); err != nil {
		t.Errorf("%v:\n%s", err, out)
	}

	if got, err := os.ReadFile(path); err != nil || string(got) != old {
		t.Errorf("the old report = %d bytes, %v; want it as it was", len(got), err)
	}

	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("left behind: %v", entries)
	}
}

func writePastTheLimit(t *testing.T, dir string) {
	t.Helper()

	// Past the limit a write also raises SIGXFSZ, which would end the process.
	signal.Ignore(syscall.SIGXFSZ)

	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: 4096, Max: 4096}); err != nil {
		t.Skip(err)
	}

	path, big := filepath.Join(dir, "known.txt"), make([]byte, 64<<10)

	for i, err := range []error{
		Replace(path, big, 0o600),
		WriteFile(path, big, 0o600, Roots(dir)),
		Replace(filepath.Join(dir, "fresh.txt"), big, 0o600),
	} {
		if err == nil {
			t.Errorf("write %d: no error past the limit", i)
		}
	}
}
