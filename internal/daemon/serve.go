//go:build !wasm

package daemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/cfmleditor/clif/internal/flock"
	"github.com/cfmleditor/clif/internal/index"
	cflog "github.com/cfmleditor/clif/internal/log"
	"github.com/cfmleditor/clif/internal/server"
	"go.lsp.dev/jsonrpc2"
)

// Serve listens on the given Unix socket path and serves LSP sessions sharing
// a single Index. It blocks until ctx is cancelled. If a ConnTracker is
// provided, each socket connection is tracked.
func Serve(ctx context.Context, sockPath string, log cflog.Logger, idx *index.Index, ct *ConnTracker, settings *server.Settings) error {
	if err := prepareSocketDir(filepath.Dir(sockPath)); err != nil {
		return fmt.Errorf("not serving on %s: %w", sockPath, err)
	}

	ln, err := bindUnixSocket(ctx, sockPath)
	if err != nil {
		return err
	}

	// Closing the listener is the whole of the cleanup: a UnixListener that
	// created its own socket file unlinks that file on Close, and the
	// goroutine below closes it the moment ctx is cancelled — while this
	// daemon still holds the binding, so the name it removes is certainly its
	// own. TestUnixListenerUnlinksOnClose pins that behaviour, since the
	// reasoning here depends on it.
	//
	// There used to be an os.Remove(sockPath) here too, after wg.Wait() had
	// drained every connection. It could never remove this daemon's socket:
	// Close had already unlinked it, possibly long before. What it removed was
	// whatever had taken the path since — a successor's socket. That is a
	// stray unlink by construction rather than a race lost occasionally.
	//
	// It happens because a closed listener leaves the path free while this
	// daemon is still draining. An editor starting then dials, fails,
	// concludes no daemon is running, and binds its own socket there. The
	// successor never notices it was unlinked: it goes on serving the client
	// it already has over an inode with no name, so from the inside it is a
	// working daemon, while from the outside every editor started afterwards
	// dials nothing, becomes a daemon of its own, and builds its own copy of
	// the workspace index. The visible cost is memory and repeated indexing
	// that read as a leak rather than a lifecycle bug.
	//
	// Comparing os.Stat identity before removing is the fix that looks right
	// and is not: a successor binding straight after the unlink is routinely
	// handed the inode just freed, so os.SameFile calls the two sockets the
	// same file. It passed on macOS and failed on Linux, where inode reuse is
	// prompt. There is nothing to compare — the correct number of removes on
	// this path is none.
	defer func() { _ = ln.Close() }()

	// The directory is already private; the socket is too, so loosening the
	// directory later does not open it.
	if err := os.Chmod(sockPath, 0o600); err != nil {
		return err
	}

	log.Info("daemon listening", cflog.String("socket", sockPath))

	var wg sync.WaitGroup

	stop := context.AfterFunc(ctx, func() {
		_ = ln.Close()
	})
	defer stop()

	for {
		c, err := ln.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
				wg.Wait()

				return nil
			default:
				return err
			}
		}

		if err := peerAllowed(c); err != nil {
			log.Warn("refusing a daemon connection", cflog.Err(err))

			_ = c.Close()

			continue
		}

		wg.Go(func() {
			defer func() { _ = c.Close() }()

			// A panic while setting up or serving one editor's session
			// (applying the config, building the server) ends that
			// session, not the daemon every other editor is connected to.
			defer func() {
				if r := recover(); r != nil {
					cflog.Recovered(log, "daemon session panic", r)
				}
			}()

			if ct != nil {
				ct.Add()
				defer ct.Remove()
			}

			stream := jsonrpc2.NewStream(c)
			conn := jsonrpc2.NewConn(stream)

			srv := server.NewServer(conn, cflog.Fork(log), idx)
			defer srv.Close()

			settings.Apply(srv)

			// Exit ends this editor's session: closing the socket wakes the
			// read loop, and the daemon serves the others on.
			srv.OnExit = func(int) { _ = c.Close() }

			conn.Go(ctx, srv.Handler())

			select {
			case <-conn.Done():
			case <-ctx.Done():
				_ = c.Close()

				<-conn.Done()
			}
		})
	}
}

// bindUnixSocket binds sockPath without clobbering a live daemon. It tries to
// listen directly first; if the path is already in use, it acquires a sibling
// lock file, probes the existing socket to verify whether another daemon is
// alive, and removes the socket file only when the probe fails.
func bindUnixSocket(ctx context.Context, sockPath string) (net.Listener, error) {
	var lc net.ListenConfig

	if ln, err := lc.Listen(ctx, "unix", sockPath); err == nil {
		return ln, nil
	}

	lockPath := sockPath + ".lock"

	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // sibling of validated private socket path
	if err == nil {
		defer func() { _ = lockFile.Close() }()

		locked, unsupported := false, false

		for range 20 {
			ok, lockErr := flock.TryLock(lockFile)
			if errors.Is(lockErr, flock.ErrUnsupported) {
				unsupported = true

				break
			}

			if ok {
				locked = true

				break
			}

			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(25 * time.Millisecond):
			}
		}

		if locked {
			defer flock.Unlock(lockFile)
		} else {
			// Another daemon is actively binding; probe to see if it succeeded.
			if c, dialErr := (&net.Dialer{Timeout: 200 * time.Millisecond}).DialContext(ctx, "unix", sockPath); dialErr == nil {
				_ = c.Close()

				return nil, fmt.Errorf("daemon already listening on %s", sockPath)
			}

			if !unsupported {
				return nil, fmt.Errorf("another daemon holds bind lock %s", lockPath)
			}
		}
	}

	// Retry once under the lock in case the previous holder unlinked and exited.
	ln, listenErr := lc.Listen(ctx, "unix", sockPath)
	if listenErr == nil {
		return ln, nil
	}

	// Probe the existing socket before removing it: never unlink a live daemon's socket.
	if c, dialErr := (&net.Dialer{Timeout: 200 * time.Millisecond}).DialContext(ctx, "unix", sockPath); dialErr == nil {
		_ = c.Close()

		return nil, fmt.Errorf("daemon already listening on %s: %w", sockPath, listenErr)
	}

	_ = os.Remove(sockPath)

	return lc.Listen(ctx, "unix", sockPath)
}
