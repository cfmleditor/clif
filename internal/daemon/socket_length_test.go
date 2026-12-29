//go:build !wasm

package daemon

import (
	"path/filepath"
	"strings"
	"testing"
)

// A socket whose path is over the system's limit is never listened on, and
// every editor then has a server of its own.
func TestASocketsFolderLeavesRoomForItsName(t *testing.T) {
	name := filepath.Base((&Config{Name: "x"}).socketPathFor("01234567"))

	for _, dir := range []string{
		"/tmp/clif-0",
		"/var/folders/td/609dj45d7gl546wl1mn7dsbh0000gn/T/clif-501",
		"/var/folders/td/609dj45d7gl546wl1mn7dsbh0000gn/T/clif-1234567890",
	} {
		got := shortEnough(dir)
		if n := len(got) + 1 + len(name); n > socketPathLimit {
			t.Errorf("%s: a socket's path is %d bytes", got, n)
		}

		if !strings.HasSuffix(got, filepath.Base(dir)) {
			t.Errorf("%s became %s, which does not name the user", dir, got)
		}

		if len(dir)+1+len(name) <= socketPathLimit && got != dir {
			t.Errorf("%s became %s for no reason", dir, got)
		}
	}
}
