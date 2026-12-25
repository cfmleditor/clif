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

func TestMCPWorkspaceChildResolverExitsBatchModeAndInvalidates(t *testing.T) {
	root := t.TempDir()
	subDir := filepath.Join(root, "subapp")

	if err := os.MkdirAll(subDir, 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(subDir, ".clif.json"), []byte(`{"workspaceName":"subapp"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	caller := filepath.Join(subDir, "Caller.cfc")
	if err := os.WriteFile(caller, []byte("component { function run() { return new Target(); } }\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ws := newMCPWorkspace(root)

	env, _, err := ws.get()
	if err != nil {
		t.Fatalf("initial ws.get failed: %v", err)
	}

	child := env.opt.ResolverFor(env.resolver, caller)
	if child == env.resolver {
		t.Fatal("expected distinct child resolver for subapp .clif.json")
	}

	if child.SnapshotScan {
		t.Fatal("expected child resolver to exit batch mode (SnapshotScan=false)")
	}

	// Initially Target.cfc does not exist, so ResolveFunc caches a path miss.
	if got := child.ResolveFunc("Target", "ok", subDir); got != nil {
		t.Fatalf("expected initial miss for Target.ok, got %+v", got)
	}

	// Create Target.cfc on disk and refresh workspace; child path cache must be invalidated.
	target := filepath.Join(subDir, "Target.cfc")
	if err := os.WriteFile(target, []byte("component { function ok() {} }\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, _, err := ws.get(); err != nil {
		t.Fatalf("refresh ws.get failed: %v", err)
	}

	if got := child.ResolveFunc("Target", "ok", subDir); got == nil || got.Name != "ok" {
		t.Fatalf("after refresh, child.ResolveFunc(Target, ok) = %+v, want ok", got)
	}
}

func TestFormatOptionsForCachesBrokenConfigErrors(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".clif.json")

	if err := os.WriteFile(cfgPath, []byte("{broken json"), 0o600); err != nil {
		t.Fatal(err)
	}

	lookup := formatOptionsFor("", false)
	if _, err := lookup(filepath.Join(dir, "A.cfc")); err == nil {
		t.Fatal("expected error for broken .clif.json")
	}

	// Fix the config on disk; a second lookup for another file in the same
	// directory should return the cached error without re-walking/re-reading.
	if err := os.WriteFile(cfgPath, []byte(`{"workspaceName":"fixed"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := lookup(filepath.Join(dir, "B.cfc")); err == nil {
		t.Fatal("expected cached broken-config error for second file in same directory")
	}
}

func TestToLFBytesZeroCopyAndNormalizes(t *testing.T) {
	lf := []byte("line1\nline2\n")
	got := toLFBytes(lf)

	if &got[0] != &lf[0] {
		t.Fatal("expected toLFBytes to return LF-only input without copying")
	}

	cases := map[string]string{
		"a\r\nb\r\n":   "a\nb\n",
		"a\rb\r":       "a\nb\n",
		"a\r\nb\rc\nd": "a\nb\nc\nd",
		"\r\n":         "\n",
		"\r":           "\n",
	}

	for in, want := range cases {
		if out := string(toLFBytes([]byte(in))); out != want {
			t.Errorf("toLFBytes(%q) = %q, want %q", in, out, want)
		}
	}
}

func TestLineDiffStreamingEdgeCases(t *testing.T) {
	if got := lineDiff("same\nlines\n", "same\nlines\n", 10); got != "" {
		t.Fatalf("identical inputs returned %q, want empty", got)
	}

	if got := lineDiff("a", "a\nb", 10); got != "L2 + b\n" {
		t.Fatalf("appended line without trailing LF = %q, want %q", got, "L2 + b\n")
	}

	if got := lineDiff("a\n", "a\nb\n", 10); got != "L2 + b\n" {
		t.Fatalf("appended line with trailing LF = %q, want %q", got, "L2 + b\n")
	}

	if got := lineDiff("a\nb\n", "a\n", 10); got != "L2 - b\n" {
		t.Fatalf("removed line with trailing LF = %q, want %q", got, "L2 - b\n")
	}
}
