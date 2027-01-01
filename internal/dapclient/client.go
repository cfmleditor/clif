// Package dapclient is a Debug Adapter Protocol client: it speaks DAP to a
// debug adapter over a connection (a TCP socket to Lucee's Extension Debugger,
// or the pipes of an adapter process), correlating responses to requests and
// handing events to one callback, in order.
//
// It knows nothing of CFML. internal/cfdebug/dapsession builds a debugger on it.
package dapclient

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	cflog "github.com/cfmleditor/clif/internal/log"
)

// Event is an adapter's event.
type Event struct {
	Name string
	Body json.RawMessage
}

// Client is one DAP connection.
type Client struct {
	rw      io.ReadWriteCloser
	pending map[int]chan *reply
	onEvent func(Event)
	done    chan struct{}
	wake    chan struct{}
	evQ     []Event
	err     error
	seq     int
	mu      sync.Mutex // pending, seq, evQ, err
	wmu     sync.Mutex // writes
	once    sync.Once
}

type reply struct {
	body    json.RawMessage
	message string
	err     error
	ok      bool
}

// ErrClosed is returned by calls on a connection that has ended.
var ErrClosed = errors.New("the debug adapter's connection has closed")

// New starts a client on a connection. onEvent, if not nil, is called for each
// event from one goroutine, in order, and never while the client holds a lock,
// so it may make calls.
func New(rw io.ReadWriteCloser, onEvent func(Event)) *Client {
	c := &Client{
		rw: rw, onEvent: onEvent, pending: map[int]chan *reply{},
		done: make(chan struct{}), wake: make(chan struct{}, 1),
	}

	go c.readLoop()
	go c.eventLoop()

	return c
}

// Dial connects to an adapter listening on addr.
func Dial(ctx context.Context, addr string, timeout time.Duration, onEvent func(Event)) (*Client, error) {
	d := net.Dialer{Timeout: timeout}

	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}

	return New(conn, onEvent), nil
}

// Done is closed when the connection ends.
func (c *Client) Done() <-chan struct{} { return c.done }

// Close ends the connection.
func (c *Client) Close() {
	c.fail(ErrClosed)
	_ = c.rw.Close()
}

func (c *Client) fail(err error) {
	c.once.Do(func() {
		c.mu.Lock()
		c.err = err

		for id, ch := range c.pending {
			ch <- &reply{err: err, message: err.Error()}

			delete(c.pending, id)
		}
		c.mu.Unlock()

		close(c.done)
		_ = c.rw.Close()
	})
}

// Call sends a request and waits for its response, decoding the body into out
// (if not nil). A response with success false is an error carrying the
// adapter's message.
func (c *Client) Call(ctx context.Context, command string, args, out any) error {
	var raw json.RawMessage

	if args != nil {
		b, err := json.Marshal(args)
		if err != nil {
			return err
		}

		raw = b
	}

	ch := make(chan *reply, 1)

	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()

		return c.err
	}

	c.seq++
	id := c.seq
	c.pending[id] = ch
	c.mu.Unlock()

	msg, err := json.Marshal(map[string]any{"seq": id, "type": "request", "command": command, "arguments": raw})
	if err != nil {
		return err
	}

	if err := c.write(ctx, msg); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()

		return err
	}

	select {
	case r := <-ch:
		if !r.ok {
			if r.err != nil {
				return fmt.Errorf("%s: %w", command, r.err)
			}

			return fmt.Errorf("%s: %s", command, cmpOr(r.message, "failed"))
		}

		if out != nil && len(r.body) > 0 {
			return json.Unmarshal(r.body, out)
		}

		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()

		return ctx.Err()
	}
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}

	return b
}

func (c *Client) write(ctx context.Context, data []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()

	if dl, ok := ctx.Deadline(); ok {
		if wd, ok := c.rw.(interface{ SetWriteDeadline(time.Time) error }); ok {
			_ = wd.SetWriteDeadline(dl)
			defer func() { _ = wd.SetWriteDeadline(time.Time{}) }()
		}
	}

	if _, err := fmt.Fprintf(c.rw, "Content-Length: %d\r\n\r\n", len(data)); err != nil {
		c.fail(err)

		return err
	}

	_, err := c.rw.Write(data)
	if err != nil {
		c.fail(err)
	}

	return err
}

type incoming struct {
	Type      string          `json:"type"`
	Command   string          `json:"command"`
	Event     string          `json:"event"`
	Message   string          `json:"message"`
	Body      json.RawMessage `json:"body"`
	Seq       int             `json:"seq"`
	RequestID int             `json:"request_seq"`
	Success   bool            `json:"success"`
}

func (c *Client) readLoop() {
	br := bufio.NewReader(c.rw)

	for {
		data, err := readMessage(br)
		if err != nil {
			c.fail(err)

			return
		}

		var m incoming
		if err := json.Unmarshal(data, &m); err != nil {
			c.fail(fmt.Errorf("invalid DAP message: %w", err))

			return
		}

		switch m.Type {
		case "response":
			c.mu.Lock()
			ch := c.pending[m.RequestID]
			delete(c.pending, m.RequestID)
			c.mu.Unlock()

			if ch != nil {
				ch <- &reply{body: m.Body, message: m.Message, ok: m.Success}
			}
		case "event":
			c.mu.Lock()
			c.evQ = append(c.evQ, Event{Name: m.Event, Body: m.Body})
			c.mu.Unlock()

			select {
			case c.wake <- struct{}{}:
			default:
			}
		case "request":
			// A reverse request (runInTerminal, startDebugging): not supported.
			resp, err := json.Marshal(struct {
				Type       string `json:"type"`
				Command    string `json:"command"`
				Message    string `json:"message"`
				Seq        int    `json:"seq"`
				RequestSeq int    `json:"request_seq"`
				Success    bool   `json:"success"`
			}{
				Type:       "response",
				Command:    m.Command,
				Message:    "not supported by this client",
				Seq:        1,
				RequestSeq: m.Seq,
				Success:    false,
			})
			if err == nil {
				// Not from the read loop: a write that blocks there would stop it
				// reading, and the adapter may be blocked writing to us.
				go func() { _ = c.write(context.Background(), resp) }()
			}
		}
	}
}

func (c *Client) eventLoop() {
	for {
		select {
		case <-c.wake:
		case <-c.done:
			// Whatever arrived before the end is still delivered.
			c.drain()

			return
		}

		c.drain()
	}
}

func (c *Client) drain() {
	for {
		c.mu.Lock()
		q := c.evQ
		c.evQ = nil
		c.mu.Unlock()

		if len(q) == 0 {
			return
		}

		for _, e := range q {
			if c.onEvent != nil {
				cflog.Guard(nil, "debugger event callback panic", func() { c.onEvent(e) })
			}
		}
	}
}

const (
	maxDAPHeaderLine = 8192
	maxDAPHeaders    = 64
	maxDAPBody       = 64 << 20
)

func readBoundedHeaderLine(br *bufio.Reader) (string, error) {
	var buf []byte

	for {
		frag, err := br.ReadSlice('\n')
		if len(buf)+len(frag) > maxDAPHeaderLine {
			return "", errors.New("DAP header line too long")
		}

		buf = append(buf, frag...)

		if !errors.Is(err, bufio.ErrBufferFull) {
			if err != nil {
				return "", err
			}

			return strings.TrimRight(string(buf), "\r\n"), nil
		}
	}
}

func readMessage(br *bufio.Reader) ([]byte, error) {
	n := -1
	seenLength := false

	for count := 0; ; count++ {
		if count >= maxDAPHeaders {
			return nil, errors.New("too many DAP headers")
		}

		line, err := readBoundedHeaderLine(br)
		if err != nil {
			return nil, err
		}

		if line == "" {
			break
		}

		if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(k, "Content-Length") {
			if seenLength {
				return nil, errors.New("duplicate Content-Length")
			}

			seenLength = true

			if n, err = strconv.Atoi(strings.TrimSpace(v)); err != nil {
				return nil, err
			}

			if n < 0 {
				return nil, errors.New("bad Content-Length")
			}
		}
	}

	if n <= 0 || n > maxDAPBody {
		return nil, errors.New("bad Content-Length")
	}

	buf, err := io.ReadAll(io.LimitReader(br, int64(n)))
	if err != nil {
		return nil, err
	}

	if len(buf) != n {
		return nil, io.ErrUnexpectedEOF
	}

	return buf, nil
}
