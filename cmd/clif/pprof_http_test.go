//go:build !wasip1

package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestPprofLoopbackAddr(t *testing.T) {
	t.Parallel()

	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "", want: ""},
		{in: "1", want: "127.0.0.1:0"},
		{in: "true", want: "127.0.0.1:0"},
		{in: ":6060", want: "127.0.0.1:6060"},
		{in: "127.0.0.1:6060", want: "127.0.0.1:6060"},
		{in: "localhost:6060", want: "localhost:6060"},
		{in: "[::1]:6060", want: "[::1]:6060"},
		{in: "0.0.0.0:6060", wantErr: true},
		{in: "192.168.1.5:6060", wantErr: true},
		{in: "not-an-addr", wantErr: true},
	}

	for _, tc := range cases {
		got, err := pprofLoopbackAddr(tc.in)
		if (err != nil) != tc.wantErr {
			t.Errorf("pprofLoopbackAddr(%q): err=%v, wantErr=%v", tc.in, err, tc.wantErr)

			continue
		}

		if got != tc.want {
			t.Errorf("pprofLoopbackAddr(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestStartPprofServer(t *testing.T) {
	t.Parallel()

	addr, stop := startPprofServer("127.0.0.1:0")
	if addr == "" {
		t.Fatal("expected bound pprof address")
	}
	defer stop()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/debug/pprof/", http.NoBody)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /debug/pprof/: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}

	if !strings.Contains(string(body), "goroutine") {
		t.Fatalf("expected pprof index to mention goroutine, got %q", string(body))
	}

	cmdReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/debug/pprof/cmdline", http.NoBody)
	if err != nil {
		t.Fatalf("new cmdline request: %v", err)
	}

	cmdResp, err := http.DefaultClient.Do(cmdReq)
	if err != nil {
		t.Fatalf("GET /debug/pprof/cmdline: %v", err)
	}
	defer func() { _ = cmdResp.Body.Close() }()

	if cmdResp.StatusCode != http.StatusNotFound {
		t.Fatalf("/debug/pprof/cmdline status = %d, want 404", cmdResp.StatusCode)
	}
}
