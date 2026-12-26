//go:build !wasip1

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/codemap/mcp"
	"github.com/cfmleditor/clif/internal/daemon"
	"github.com/cfmleditor/clif/internal/index"
	cflog "github.com/cfmleditor/clif/internal/log"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/server"
	"github.com/cfmleditor/clif/internal/testutil"
)

func TestMCPDaemonClientSharesLiveIndex(t *testing.T) {
	root := t.TempDir()
	svc := filepath.Join(root, "OrderService.cfc")
	content := strings.Join([]string{
		`component {`,
		`	public numeric function calculateTotal(required numeric subtotal) {`,
		`		return subtotal * 1.1;`,
		`	}`,
		`}`,
	}, "\n")

	if err := os.WriteFile(svc, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	idx := index.New()
	idx.IndexFile(cfpath.ToURI(svc), content)

	sockDir := testutil.SocketDir(t, "clif-mcp-*")

	sockPath := filepath.Join(sockDir, "d.sock")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	settings := &server.Settings{
		WorkspaceFolders: []string{root},
	}

	errCh := make(chan error, 1)

	go func() {
		errCh <- daemon.Serve(ctx, sockPath, cflog.NewLogger(false), idx, nil, settings)
	}()

	// Wait for the Unix socket to appear.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(sockPath); err == nil {
			break
		}

		time.Sleep(15 * time.Millisecond)
	}

	client, err := connectMCPDaemon(root, sockPath)
	if err != nil {
		t.Fatalf("connectMCPDaemon: %v", err)
	}

	defer func() { _ = client.Close() }()

	// Query symbols from the daemon's shared live index.
	syms, err := client.WorkspaceSymbols("calculateTotal")
	if err != nil {
		t.Fatalf("WorkspaceSymbols: %v", err)
	}

	if len(syms) == 0 || syms[0].Name != "calculateTotal" {
		t.Fatalf("WorkspaceSymbols = %+v, want calculateTotal", syms)
	}

	// LiveExplore via daemon should return mode=daemon-symbol + verbatim snippet.
	res, err := client.LiveExplore("calculateTotal", true)
	if err != nil {
		t.Fatalf("LiveExplore: %v", err)
	}

	m := mustMap(t, res)
	if m["mode"] != "daemon-symbol" {
		t.Errorf("mode = %v, want daemon-symbol", m["mode"])
	}

	defs, ok := m["definitions"].([]map[string]any)
	if !ok || len(defs) == 0 {
		t.Fatalf("definitions = %+v, want non-empty", m["definitions"])
	}

	if src, _ := defs[0]["source"].(string); !strings.Contains(src, "calculateTotal") {
		t.Errorf("expected source snippet containing calculateTotal, got %q", src)
	}

	// The session is asked only for what the files do not say.
	srv := &mcp.Server{LiveExplore: func(query string, source bool) (any, error) {
		return mcpLiveExplore(newMCPWorkspace(root), root, query, source)
	}}
	wireMCPDaemon(srv, client)

	for query, want := range map[string][2]string{
		"OrderService":     {"live-file", "OrderService.cfc"},
		"OrderService.cfc": {"live-file", "OrderService.cfc"},
		"calculateTotal":   {"live-symbol", "calculateTotal"},
		"calculateTo":      {"daemon-symbol", "similar"},
		"noSuchName":       {"live-symbol", "noSuchName"},
	} {
		res, err := srv.LiveExplore(query, false)
		if err != nil {
			t.Fatal(err)
		}

		if m := mustMap(t, res); m["mode"] != want[0] || !strings.Contains(fmt.Sprint(m), want[1]) {
			t.Errorf("explore %s = %v, want %v", query, m, want)
		}
	}

	cancel()

	if err := <-errCh; err != nil && !errors.Is(err, context.Canceled) {
		t.Errorf("daemon serve: %v", err)
	}
}

func TestConnectMCPDaemonRefusesInsecureSocketDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket directory mode check is unix-only")
	}

	sockDir := testutil.SocketDir(t, "clif-mcp-open-*")
	sockPath := filepath.Join(sockDir, "d.sock")

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = ln.Close() }()

	if err := os.Chmod(sockDir, 0o777); err != nil {
		t.Fatal(err)
	}

	client, err := connectMCPDaemon(t.TempDir(), sockPath)
	if err == nil {
		_ = client.Close()

		t.Fatal("connectMCPDaemon connected to a socket in a world-writable directory")
	}
}
