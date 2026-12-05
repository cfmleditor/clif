package cfdap

import (
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cfmleditor/clif/internal/lex"
)

// TracePath names a file every DAP message is appended to when it is set, one line
// each ("<-" from the client, "->" to it), with a time. It is how to see what
// an editor actually sends: set it with `clif debug --dap --trace FILE` or the
// CLIF_DAP_TRACE environment variable (an editor's launch config rarely gives
// the adapter an argument, but the environment is inherited).
var TracePath string

var secretJSONKeys = []string{
	`"secret"`,
	`"password"`,
	`"token"`,
	`"apikey"`,
	`"authorization"`,
	`"cookie"`,
}

// hideSecrets blanks the string value of sensitive JSON keys (case-insensitive)
// so a trace can be shared. It scans for keys rather than parsing, because a
// trace line must be written whatever the message holds.
func hideSecrets(text string) string {
	for _, key := range secretJSONKeys {
		text = hideSecretKey(text, key)
	}

	return text
}

func hideSecretKey(text, key string) string {
	var b strings.Builder

	for {
		i := lex.IndexFoldFrom(text, key, 0)
		if i < 0 {
			b.WriteString(text)

			return b.String()
		}

		b.WriteString(text[:i+len(key)])
		text = text[i+len(key):]

		// ':' then a string value, possibly across whitespace/newlines.
		rest := strings.TrimLeft(text, " \t\r\n")
		if !strings.HasPrefix(rest, ":") {
			continue
		}

		rest = strings.TrimLeft(rest[1:], " \t\r\n")
		if !strings.HasPrefix(rest, `"`) {
			continue
		}

		end := 1
		for end < len(rest) && rest[end] != '"' {
			if rest[end] == '\\' {
				end++
			}

			end++
		}

		b.WriteString(`:"***"`)

		if end >= len(rest) {
			return b.String()
		}

		text = rest[end+1:]
	}
}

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

	text = hideSecrets(text)

	t.mu.Lock()
	defer t.mu.Unlock()

	if t.w == nil {
		return
	}

	_, _ = io.WriteString(t.w, time.Now().Format("15:04:05.000")+" "+dir+" "+text+"\n")
}

func (t *tracer) Close() {
	if t == nil {
		return
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	if c, ok := t.w.(io.Closer); ok {
		_ = c.Close()
	}

	t.w = nil
}
