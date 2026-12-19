package main

import (
	"strings"
	"testing"
	"time"
)

// A panic rebuilding the map is that sync's error, not the server's end, and
// the build waits for another change before it runs again.
func TestAPanickingMapRebuildIsRecovered(t *testing.T) {
	w := newMCPMapWatcher(t.TempDir(), "unused.db")
	w.stamps = snapshotCFMLStamps(w.root)

	builds := 0
	w.build = func() error {
		builds++

		panic("boom")
	}

	w.pending["changed.cfc"] = struct{}{}
	w.dirtySince = time.Now().Add(-time.Hour)

	w.tick(t.Context())
	w.tick(t.Context())

	if builds != 1 {
		t.Errorf("built %d times, want 1 until something changes", builds)
	}

	if w.syncing || !strings.Contains(w.lastErr, "boom") || len(w.pending) != 1 {
		t.Errorf("syncing %v, last error %q, %d pending", w.syncing, w.lastErr, len(w.pending))
	}
}
