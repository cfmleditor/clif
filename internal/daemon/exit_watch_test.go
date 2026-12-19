//go:build !wasm

package daemon

import (
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/index"
	cflog "github.com/cfmleditor/clif/internal/log"
	"github.com/cfmleditor/clif/internal/server"
)

func lspFrame(body string, headers ...string) string {
	return strings.Join(append(headers, "Content-Length: "+strconv.Itoa(len(body))), "\r\n") + "\r\n\r\n" + body
}

// The watch sees exit however the stream is cut into writes, behind messages
// of any size, and nothing else.
func TestExitWatchFindsTheExitNotification(t *testing.T) {
	big := `{"jsonrpc":"2.0","method":"textDocument/didOpen","params":{"text":"` + strings.Repeat("x", 10000) + `"}}`

	for _, tc := range []struct {
		name   string
		stream string
		want   bool
	}{
		{"exit", lspFrame(`{"jsonrpc":"2.0","method":"exit"}`), true},
		{"after a large message", lspFrame(big) + lspFrame(`{"jsonrpc":"2.0","method":"exit"}`), true},
		{"with another header", lspFrame(`{"method":"exit","jsonrpc":"2.0"}`, "Content-Type: application/vscode-jsonrpc; charset=utf-8"), true},
		{"lower-case header", strings.Replace(lspFrame(`{"jsonrpc":"2.0","method":"exit"}`), "Content-Length", "content-length", 1), true},
		{"shutdown", lspFrame(`{"jsonrpc":"2.0","id":1,"method":"shutdown"}`), false},
		{"a request called exit", lspFrame(`{"jsonrpc":"2.0","id":2,"method":"exit"}`), false},
		{"exit in a document's text", lspFrame(`{"jsonrpc":"2.0","method":"textDocument/didChange","params":{"text":"\"method\":\"exit\""}}`), false},
		{"exit as a large message's text", lspFrame(strings.Replace(big, "xxx", `\"method\":\"exit\"`, 1)), false},
		{"not framed", `{"jsonrpc":"2.0","method":"exit"}` + strings.Repeat(" ", 5000), false},
	} {
		for _, size := range []int{1, 2, 3, 7, 64, len(tc.stream)} {
			w := &exitWatch{}

			for s := tc.stream; s != ""; {
				n := min(size, len(s))
				if wrote, err := w.Write([]byte(s[:n])); wrote != n || err != nil {
					t.Fatalf("%s: Write = %d, %v, want %d, nil", tc.name, wrote, err, n)
				}

				s = s[n:]
			}

			if got := w.exited.Load(); got != tc.want {
				t.Errorf("%s, in writes of %d: exited = %v, want %v", tc.name, size, got, tc.want)
			}
		}
	}
}

// An editor's exit ends its session on the daemon: the daemon closes that
// editor's socket and counts it out, and serves the others on. It used to
// wait for the editor to close its end, which an editor that sent exit and
// waited for the process to end never did.
func TestServeEndsASessionOnItsExit(t *testing.T) {
	t.Parallel()

	sock := shortSock(t)
	ct := NewConnTracker()

	go func() { _ = Serve(t.Context(), sock, cflog.NewLogger(false), index.New(), ct, &server.Settings{}) }()

	waitForSocket(t, sock)

	var d net.Dialer

	dial := func() net.Conn {
		c, err := d.DialContext(t.Context(), "unix", sock)
		if err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() { _ = c.Close() })

		return c
	}

	leaving, staying := dial(), dial()

	for _, c := range []net.Conn{leaving, staying} {
		if _, err := io.WriteString(c, lspFrame(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{}}}`)); err != nil {
			t.Fatal(err)
		}
	}

	waitFor(t, func() bool { return ct.Count() == 2 })

	if _, err := io.WriteString(leaving, lspFrame(`{"jsonrpc":"2.0","method":"exit"}`)); err != nil {
		t.Fatal(err)
	}

	// The daemon closes the leaving editor's socket: its reads end.
	_ = leaving.SetReadDeadline(time.Now().Add(10 * time.Second))

	if _, err := io.Copy(io.Discard, leaving); err != nil {
		t.Fatalf("the session was not ended on exit: %v", err)
	}

	waitFor(t, func() bool { return ct.Count() == 1 })

	// The other editor is still served.
	if _, err := io.WriteString(staying, lspFrame(`{"jsonrpc":"2.0","id":2,"method":"shutdown"}`)); err != nil {
		t.Fatal(err)
	}

	_ = staying.SetReadDeadline(time.Now().Add(10 * time.Second))

	buf := make([]byte, 4096)

	for got := ""; !strings.Contains(got, `"id":2`); {
		n, err := staying.Read(buf)
		if err != nil {
			t.Fatalf("the other editor's shutdown was not answered: %v", err)
		}

		got += string(buf[:n])
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()

	for deadline := time.Now().Add(10 * time.Second); !cond(); {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}

		time.Sleep(10 * time.Millisecond)
	}
}
