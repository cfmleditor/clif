package confine

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRound5_RefusesRelativeDanglingSymlinkBehindSymlinkedDir(t *testing.T) {
	ws, outside, _ := layout(t)

	// /ws/a/b/sub -> /ws (stays inside root)
	deep := filepath.Join(ws, "a", "b")
	if err := os.MkdirAll(deep, 0o750); err != nil {
		t.Fatal(err)
	}

	sub := filepath.Join(deep, "sub")
	if err := os.Symlink(ws, sub); err != nil {
		t.Fatal(err)
	}

	// /ws/report.json -> ../outside/escaped.json (dangling link escaping root)
	// Accessed via /ws/a/b/sub/report.json, joining onto unresolved Dir(/ws/a/b/sub)
	// would lexically produce /ws/a/b/outside/escaped.json (inside root!), while the
	// OS resolves it to /outside/escaped.json (outside root!).
	link := filepath.Join(ws, "report.json")
	if err := os.Symlink(filepath.Join("..", "outside", "escaped.json"), link); err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(sub, "report.json")
	if err := WriteFile(target, []byte("pwn"), 0o600, Roots(ws)); !errors.Is(err, ErrOutside) {
		t.Fatalf("WriteFile(%s) = %v, want ErrOutside", target, err)
	}

	if _, err := os.Stat(filepath.Join(outside, "escaped.json")); err == nil {
		t.Fatal("WriteFile created escaped file outside root")
	}
}
