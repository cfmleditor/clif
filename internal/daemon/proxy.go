//go:build !wasm

package daemon

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"sync"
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

func proxy(sockPath string, input io.Reader, output io.Writer) error {
	if err := checkSocket(sockPath); err != nil {
		return err
	}

	// Proxy has no context of its own: it runs for the life of the editor's
	// connection and ends when either side closes.
	var d net.Dialer

	conn, err := d.DialContext(context.Background(), "unix", sockPath)
	if err != nil {
		return err
	}

	var once sync.Once

	closeConn := func() { once.Do(func() { _ = conn.Close() }) }
	defer closeConn()

	// stdin → socket: nil when the editor's input ended, the error when the
	// daemon stopped taking it.
	fromEditor := make(chan error, 1)

	go func() {
		_, err := io.Copy(conn, input)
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
	case <-fromDaemon:
		// The read of the editor's input is not waited for without limit:
		// closing a blocking stdin does not end it, and a proxy that waited
		// sat there for ever, answering nothing.
		select {
		case err = <-fromEditor:
		case <-time.After(editorGrace):
			return ErrDaemonGone
		}
	}

	if err != nil {
		return ErrDaemonGone
	}

	return nil
}
