//go:build unix

package daemon

import (
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// proxyTo runs proxy against a daemon that hands its one connection to serve,
// with input as a server is given it: a blocking pipe, which closing does not
// interrupt. closeEditor ends that input.
func proxyTo(t *testing.T, serve func(net.Conn)) (done chan error, closeEditor func()) {
	t.Helper()

	done, _, closeEditor = proxyFromEditor(t, serve)

	return done, closeEditor
}

// proxyFromEditor is proxyTo, with send to write what the editor writes.
func proxyFromEditor(t *testing.T, serve func(net.Conn)) (done chan error, send func(string), closeEditor func()) {
	t.Helper()

	sock := shortSock(t)

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", sock)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = ln.Close() })

	if err := os.Chmod(sock, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(filepath.Dir(sock), 0o700); err != nil {
		t.Fatal(err)
	}

	go func() {
		if conn, err := ln.Accept(); err == nil {
			serve(conn)
		}
	}()

	var fds [2]int
	if err := syscall.Pipe(fds[:]); err != nil {
		t.Fatal(err)
	}

	stdin := os.NewFile(uintptr(fds[0]), "stdin")

	var closed bool

	closeEditor = func() {
		if !closed {
			closed = true
			_ = syscall.Close(fds[1])
		}
	}

	t.Cleanup(closeEditor)

	send = func(s string) {
		if _, err := syscall.Write(fds[1], []byte(s)); err != nil {
			t.Error(err)
		}
	}

	done = make(chan error, 1)

	go func() { done <- proxy(sock, stdin, io.Discard) }()

	return done, send, closeEditor
}

func proxyResult(t *testing.T, done chan error) error {
	t.Helper()

	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("proxy is still running")

		return nil
	}
}

// A daemon that goes while the editor is still there ends the proxy, which
// otherwise waited for ever on the editor's input.
func TestProxyEndsWhenTheDaemonGoes(t *testing.T) {
	done, _ := proxyTo(t, func(c net.Conn) { _ = c.Close() })

	if err := proxyResult(t, done); !errors.Is(err, ErrDaemonGone) {
		t.Errorf("proxy = %v, want ErrDaemonGone", err)
	}
}

// An editor that ends its session is a clean end.
func TestProxyEndsCleanlyWithTheEditor(t *testing.T) {
	done, closeEditor := proxyTo(t, func(c net.Conn) { _, _ = io.Copy(io.Discard, c) })

	closeEditor()

	if err := proxyResult(t, done); err != nil {
		t.Errorf("proxy = %v", err)
	}
}

// So is an "exit", on which the daemon closes just before the editor does.
func TestProxyEndsCleanlyWhenTheDaemonClosesFirstOnExit(t *testing.T) {
	gone := make(chan struct{})

	done, closeEditor := proxyTo(t, func(c net.Conn) {
		_ = c.Close()

		close(gone)
	})

	<-gone
	time.Sleep(editorGrace / 10)
	closeEditor()

	if err := proxyResult(t, done); err != nil {
		t.Errorf("proxy = %v", err)
	}
}

// An editor that sends exit and waits for the process to end, as the protocol
// lets it, is answered at once: the daemon closes on the exit, and that is the
// editor's end, not the daemon's. It used to wait out editorGrace and report
// the daemon gone, which a session without a supervisor took as its exit code.
func TestProxyEndsCleanlyOnTheEditorsExit(t *testing.T) {
	done, send, _ := proxyFromEditor(t, func(c net.Conn) {
		// The daemon reads up to the exit, then closes.
		w := &exitWatch{}
		buf := make([]byte, 64)

		for !w.exited.Load() {
			n, err := c.Read(buf)
			if err != nil {
				return
			}

			_, _ = w.Write(buf[:n])
		}

		_ = c.Close()
	})

	send(frame(`{"jsonrpc":"2.0","id":1,"method":"shutdown"}`))
	send(frame(`{"jsonrpc":"2.0","method":"exit"}`))

	started := time.Now()

	if err := proxyResult(t, done); err != nil {
		t.Errorf("proxy = %v, want nil", err)
	}

	if waited := time.Since(started); waited >= editorGrace {
		t.Errorf("proxy took %v, the whole of editorGrace, to end", waited)
	}
}

func frame(body string) string {
	return "Content-Length: " + strconv.Itoa(len(body)) + "\r\n\r\n" + body
}
