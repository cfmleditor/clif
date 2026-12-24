package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMCPWorkspaceRefreshesEditedFileOnDisk(t *testing.T) {
	dir := t.TempDir()
	cfc := filepath.Join(dir, "Service.cfc")

	if err := os.WriteFile(cfc, []byte("component {\n\tfunction alpha() { return 1; }\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ws := newMCPWorkspace(dir)

	env, _, err := ws.get()
	if err != nil {
		t.Fatalf("initial ws.get failed: %v", err)
	}

	if env.resolver.SnapshotScan {
		t.Fatal("expected SnapshotScan=false after mcpWorkspace EndBatchMode")
	}

	if len(env.resolver.Index.Lookup("alpha")) == 0 {
		t.Fatal("expected alpha to be indexed initially")
	}

	// Edit the CFC on disk (different size) and refresh; before EndBatchMode,
	// vfs.CacheMetadata served stale cached bytes and beta was never seen.
	if err := os.WriteFile(cfc, []byte("component {\n\tfunction alpha() { return 1; }\n\tfunction beta() { return 2; }\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	env, _, err = ws.get()
	if err != nil {
		t.Fatalf("refresh ws.get failed: %v", err)
	}

	if len(env.resolver.Index.Lookup("beta")) == 0 {
		t.Fatal("expected edited function beta to be indexed after refresh")
	}
}

func TestMCPMapWatcherBacksOffOnPersistentError(t *testing.T) {
	dir := t.TempDir()
	cfc := filepath.Join(dir, "App.cfc")

	if err := os.WriteFile(cfc, []byte("component {}"), 0o600); err != nil {
		t.Fatal(err)
	}

	w := newMCPMapWatcher(dir, filepath.Join(dir, "map.db"))
	w.pollInterval = 200 * time.Millisecond
	w.debounce = 0
	w.stamps = snapshotCFMLStamps(dir)

	calls := 0
	w.build = func() error {
		calls++

		return errors.New("simulated persistent error")
	}

	// Trigger a change on disk.
	if err := os.WriteFile(cfc, []byte("component { function a() {} }"), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()

	// First tick sees the edit and attempts one build, which fails and sets nextRetry.
	w.tick(ctx)

	if calls != 1 {
		t.Fatalf("expected 1 build attempt on first tick, got %d", calls)
	}

	// Immediate subsequent ticks must back off rather than hammering build every tick.
	w.tick(ctx)
	w.tick(ctx)

	if calls != 1 {
		t.Fatalf("expected backoff to suppress immediate retries, got %d calls", calls)
	}
}

func TestMCPUnresolvedReusesWorkspace(t *testing.T) {
	dir := t.TempDir()
	cfc := filepath.Join(dir, "Worker.cfc")

	if err := os.WriteFile(cfc, []byte("component {\n\tfunction run() { return missingObj.doThing(); }\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ws := newMCPWorkspace(dir)

	res, err := mcpUnresolvedWithWorkspace(ws, dir, []string{dir}, false, 10)
	if err != nil {
		t.Fatalf("mcpUnresolvedWithWorkspace failed: %v", err)
	}

	m, ok := res.(map[string]any)
	if !ok {
		t.Fatalf("expected map result, got %T", res)
	}

	if total, _ := m["total"].(int); total < 1 {
		t.Fatalf("expected at least 1 unresolved call, got %v", m["total"])
	}

	if _, err := mcpUnresolved(dir, []string{dir}, true, 10); err != nil {
		t.Fatalf("mcpUnresolved(globalDefs=true) failed: %v", err)
	}
}
