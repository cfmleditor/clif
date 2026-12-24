//go:build !wasip1

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"

	"github.com/cfmleditor/clif/internal/supervise"
	"github.com/cfmleditor/clif/internal/vfs"
	"go.lsp.dev/jsonrpc2"
)

// supervisedEnv marks the language server a supervisor started, which serves
// instead of supervising again. noSupervisorEnv turns supervision off.
const (
	supervisedEnv   = "CLIF_SUPERVISED"
	noSupervisorEnv = "CLIF_NO_SUPERVISOR"
)

// serveLanguage runs the language server, under a supervisor that restarts it
// after a crash and replays the editor's session to it (internal/supervise),
// unless this process is the supervised server or supervision is switched off.
func serveLanguage() {
	if os.Getenv(supervisedEnv) != "" || os.Getenv(noSupervisorEnv) != "" {
		runServer()

		return
	}

	code := supervise.Run(context.Background(), supervise.Options{
		Start:  startServerChild,
		Editor: jsonrpc2.NewStream(vfs.Stdio()),
		Log: func(msg string) {
			fmt.Fprintf(os.Stderr, "clif supervisor: %s\n", msg)
		},
	})

	os.Exit(code)
}

// execChild is a language server started as a child process.
type execChild struct {
	cmd    *exec.Cmd
	stream jsonrpc2.Stream
}

func startServerChild() (supervise.Child, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}

	cmd := exec.CommandContext(context.Background(), exe) //nolint:gosec // this binary, run again as the server it supervises

	cmd.Env = append(os.Environ(), supervisedEnv+"=1")
	cmd.Stderr = os.Stderr

	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}

	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = in.Close()

		return nil, err
	}

	if err := cmd.Start(); err != nil {
		_ = in.Close()
		_ = out.Close()

		return nil, err
	}

	return &execChild{cmd: cmd, stream: jsonrpc2.NewStream(childPipes{out, in})}, nil
}

func (c *execChild) Stream() jsonrpc2.Stream { return c.stream }

func (c *execChild) Kill() {
	if c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
}

func (c *execChild) Wait() int {
	err := c.cmd.Wait()
	if err == nil {
		return 0
	}

	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return 1
	}

	if exit.ExitCode() >= 0 {
		return exit.ExitCode()
	}

	// Ended by a signal. A broken pipe is told apart, because after the
	// session has ended it is how a server that was still writing dies.
	if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() && status.Signal() == syscall.SIGPIPE {
		return supervise.ExitBrokenPipe
	}

	return 1
}

// childPipes is a child's stdout and stdin as one connection. Closing it
// closes the child's stdin alone, as supervise.Child's Stream asks; Wait closes
// the stdout pipe once the child has gone.
type childPipes struct {
	io.Reader
	w io.WriteCloser
}

func (p childPipes) Write(b []byte) (int, error) { return p.w.Write(b) }

func (p childPipes) Close() error {
	return p.w.Close()
}

// reloadRequests is the server's RequestRestart for this process, and the
// channel it signals: a supervised server ends with supervise.ExitReload when
// a config change asks for it and allowed says it may, and the supervisor
// starts a new one that reads the config afresh. An unsupervised server
// (CLIF_NO_SUPERVISOR) has no one to start it again, so it gets none, and its
// user is told to restart it instead.
func reloadRequests(allowed func() bool) (func() bool, <-chan struct{}) {
	if os.Getenv(supervisedEnv) == "" {
		return nil, nil
	}

	reload := make(chan struct{}, 1)

	return func() bool {
		if !allowed() {
			return false
		}

		select {
		case reload <- struct{}{}:
		default:
		}

		return true
	}, reload
}
