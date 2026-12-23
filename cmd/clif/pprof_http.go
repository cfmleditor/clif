//go:build !wasip1

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	httppprof "net/http/pprof"
	"os"
	"strings"
	"time"
)

const pprofEnv = "CLIF_PPROF"

// pprofLoopbackAddr validates and normalizes CLIF_PPROF to a loopback TCP
// address so pprof is never exposed beyond the local machine.
//
// Accepted values:
//   - "1" or "true": ephemeral loopback port ("127.0.0.1:0")
//   - ":<port>": normalized to "127.0.0.1:<port>"
//   - "<host>:<port>" where host is "localhost" or a loopback IP (127.0.0.1, ::1)
func pprofLoopbackAddr(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", nil
	}

	if v == "1" || strings.EqualFold(v, "true") {
		return "127.0.0.1:0", nil
	}

	if strings.HasPrefix(v, ":") {
		v = "127.0.0.1" + v
	}

	host, port, err := net.SplitHostPort(v)
	if err != nil {
		return "", fmt.Errorf("invalid %s address %q: %w", pprofEnv, raw, err)
	}

	if host != "localhost" {
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return "", fmt.Errorf("%s must bind to a loopback address, got %q", pprofEnv, host)
		}
	}

	return net.JoinHostPort(host, port), nil
}

// isSupervisorProcess reports whether this invocation is the outer LSP
// supervisor that will immediately spawn the real server as a child process.
// The supervisor skips CLIF_PPROF so the child owns the requested port.
func isSupervisorProcess() bool {
	return len(os.Args) == 1 && os.Getenv(supervisedEnv) == "" && os.Getenv(noSupervisorEnv) == ""
}

// startPprofServer starts a localhost-only net/http/pprof server when
// CLIF_PPROF is set and returns its bound address and a shutdown function.
func startPprofServer(raw string) (string, func()) {
	addr, err := pprofLoopbackAddr(raw)
	if err != nil {
		fmt.Fprintf(os.Stderr, "clif: %v\n", err)

		return "", func() {}
	}

	if addr == "" {
		return "", func() {}
	}

	var lc net.ListenConfig

	ln, err := lc.Listen(context.Background(), "tcp", addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "clif: pprof listen %s: %v\n", addr, err)

		return "", func() {}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", httppprof.Index)
	// /debug/pprof/cmdline is intentionally omitted so CLI flags (e.g. --secret)
	// are never exposed to other local users over loopback HTTP.
	mux.HandleFunc("/debug/pprof/profile", httppprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", httppprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", httppprof.Trace)

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	bound := ln.Addr().String()
	fmt.Fprintf(os.Stderr, "clif: pprof listening on http://%s/debug/pprof/\n", bound)

	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(os.Stderr, "clif: pprof server error: %v\n", err)
		}
	}()

	return bound, func() {
		_ = srv.Close()
	}
}
