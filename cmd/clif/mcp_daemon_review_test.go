package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An answer that differed for a file that exists outside the workspace would
// say what is on the host.
func TestReview654DaemonExploreStaysInTheWorkspace(t *testing.T) {
	outside := t.TempDir()
	there := filepath.Join(outside, "there.cfc")

	if err := os.WriteFile(there, []byte("component {}"), 0o600); err != nil {
		t.Fatal(err)
	}

	c := &mcpDaemonClient{root: t.TempDir()}

	for _, query := range []string{there, filepath.Join(outside, "missing.cfc")} {
		_, err := c.LiveExplore(query, false)
		if err == nil || !strings.Contains(err.Error(), "outside the workspace") {
			t.Errorf("%s: %v", query, err)
		}
	}
}
