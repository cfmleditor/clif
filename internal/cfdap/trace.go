package cfdap

import (
	"io"
	"os"
	"regexp"
	"strconv"
	"sync"
	"time"
)

// TracePath names a file every DAP message is appended to when it is set, one line
// each ("<-" from the client, "->" to it), with a time. It is how to see what
// an editor actually sends: set it with `clif debug --dap --trace FILE` or the
// CLIF_DAP_TRACE environment variable (an editor's launch config rarely gives
// the adapter an argument, but the environment is inherited).
var TracePath string

// secretField hides a secret an attach carries (Lucee's), so a trace can be
// shared.
var secretField = regexp.MustCompile(`("secret"\s*:\s*)"(?:[^"\\]|\\.)*"`)

type tracer struct {
	w  io.Writer
	mu sync.Mutex
}

func newTracer() *tracer {
	path := TracePath
	if path == "" {
		path = os.Getenv("CLIF_DAP_TRACE")
	}

	if path == "" {
		return nil
	}

	//nolint:gosec // G304: the path is the one the user asked to trace to
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil
	}

	t := &tracer{w: f}
	t.line("--", "trace started, pid "+strconv.Itoa(os.Getpid()))

	return t
}

func (t *tracer) line(dir, text string) {
	if t == nil {
		return
	}

	text = string(secretField.ReplaceAll([]byte(text), []byte(`${1}"***"`)))

	t.mu.Lock()
	defer t.mu.Unlock()

	_, _ = io.WriteString(t.w, time.Now().Format("15:04:05.000")+" "+dir+" "+text+"\n")
}
