//go:build !wasm

package daemon

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ErrDaemonGone is Proxy's answer when the daemon closed the connection, or
// stopped taking what was written to it, with the editor still there.
var ErrDaemonGone = errors.New("the daemon closed the connection")

// editorGrace is how long the editor has to close its end after the daemon
// closes, before the daemon is taken to have gone: an "exit" ends both, the
// daemon's first.
const editorGrace = time.Second

// Proxy connects to an existing daemon socket and bridges it to stdio.
// Returns nil when the editor ended the session, and ErrDaemonGone when the
// daemon did. A socket another user could have put there is not dialled
// (checkSocket): the editor's session would be theirs to answer.
func Proxy(sockPath string) error {
	return proxy(sockPath, os.Stdin, os.Stdout)
}

// Dial verifies that sockPath is a Unix domain socket inside a private
// directory owned by the current user, connects to it, and confirms via peer
// credentials that the listening process belongs to the same user.
func Dial(ctx context.Context, sockPath string) (net.Conn, error) {
	if err := checkSocket(sockPath); err != nil {
		return nil, err
	}

	var d net.Dialer

	conn, err := d.DialContext(ctx, "unix", sockPath)
	if err != nil {
		return nil, err
	}

	if err := peerAllowed(conn); err != nil {
		_ = conn.Close()

		return nil, err
	}

	return conn, nil
}

func proxy(sockPath string, input io.Reader, output io.Writer) error {
	// Proxy has no context of its own: it runs for the life of the editor's
	// connection and ends when either side closes.
	conn, err := Dial(context.Background(), sockPath)
	if err != nil {
		return err
	}

	var once sync.Once

	closeConn := func() { once.Do(func() { _ = conn.Close() }) }
	defer closeConn()

	// stdin → socket: nil when the editor's input ended, the error when the
	// daemon stopped taking it.
	fromEditor := make(chan error, 1)

	// The editor's messages are watched on their way past for exit, before
	// the daemon is given them: a daemon that closes after it has the
	// editor's exit is ending the session it was asked to end, not gone.
	watch := &exitWatch{}

	go func() {
		_, err := io.Copy(io.MultiWriter(watch, conn), input)
		fromEditor <- err

		closeConn()
	}()

	// socket → stdout
	fromDaemon := make(chan struct{})

	go func() {
		defer close(fromDaemon)

		_, _ = io.Copy(output, conn)
	}()

	select {
	case err = <-fromEditor:
		closeConn()
		<-fromDaemon

		if watch.exited.Load() {
			return nil
		}
	case <-fromDaemon:
		// The read of the editor's input is not waited for without limit:
		// closing a blocking stdin does not end it, and a proxy that waited
		// sat there for ever, answering nothing.
		if watch.exited.Load() {
			return nil
		}

		select {
		case err = <-fromEditor:
			if watch.exited.Load() {
				return nil
			}
		case <-time.After(editorGrace):
			if watch.exited.Load() {
				return nil
			}

			return ErrDaemonGone
		}
	}

	if err != nil {
		return ErrDaemonGone
	}

	return nil
}

// exitWatch reads the editor's side of the session as LSP frames
// (Content-Length headers, then the body) and records when one is the exit
// notification. It never fails a write: what it cannot read as a frame it
// stops reading, and the relay goes on as before. Only a small body is held:
// an exit notification is a few dozen bytes, and a larger body (a didOpen of
// a big file) is counted past, not kept.
type exitWatch struct {
	headers []byte // the header block being read
	body    []byte // a small body being read
	need    int    // bytes of the current body still to come; 0 while in headers
	skip    bool   // the current body is too large to be exit, and is not kept
	broken  bool
	exited  atomic.Bool
}

const (
	// maxWatchedHeaders bounds a frame's header block, a line or two.
	maxWatchedHeaders = 4096
	// maxExitBody is more than any exit notification takes.
	maxExitBody = 256
)

func (w *exitWatch) Write(p []byte) (int, error) {
	n := len(p)

	for len(p) > 0 && !w.broken && !w.exited.Load() {
		if w.need == 0 {
			p = w.readHeaders(p)

			continue
		}

		take := min(w.need, len(p))
		if !w.skip {
			w.body = append(w.body, p[:take]...)
		}

		w.need -= take
		p = p[take:]

		if w.need == 0 && !w.skip && isExit(w.body) {
			w.exited.Store(true)
		}
	}

	return n, nil
}

// readHeaders takes header bytes from p, and starts the body once the block
// ends; it returns what of p is left.
func (w *exitWatch) readHeaders(p []byte) []byte {
	// The block's end may straddle two writes, so it is looked for in what is
	// held and what has come.
	held := len(w.headers)
	w.headers = append(w.headers, p...)

	end := bytes.Index(w.headers, []byte("\r\n\r\n"))
	if end < 0 {
		w.broken = len(w.headers) > maxWatchedHeaders

		return nil
	}

	length, ok := contentLength(w.headers[:end])
	rest := p[end+4-held:]
	w.headers = w.headers[:0]

	if !ok {
		w.broken = true

		return nil
	}

	w.need, w.skip, w.body = length, length > maxExitBody, w.body[:0]

	return rest
}

// isExit reports whether body is the exit notification.
func isExit(body []byte) bool {
	var msg struct {
		Method string         `json:"method"`
		ID     jsontext.Value `json:"id"`
	}

	return json.Unmarshal(body, &msg) == nil && msg.Method == "exit" && len(msg.ID) == 0
}

// contentLength is the Content-Length a frame's header block gives.
func contentLength(headers []byte) (int, bool) {
	for line := range bytes.SplitSeq(headers, []byte("\r\n")) {
		name, value, ok := bytes.Cut(line, []byte(":"))
		if !ok || !strings.EqualFold(string(bytes.TrimSpace(name)), "content-length") {
			continue
		}

		n, err := strconv.Atoi(string(bytes.TrimSpace(value)))

		return n, err == nil && n > 0
	}

	return 0, false
}
