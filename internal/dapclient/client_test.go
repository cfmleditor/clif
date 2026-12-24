package dapclient

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// serve answers requests on the other end of a pipe: echo returns the
// arguments, fail fails, and "stopme" sends an event first.
func serve(t *testing.T, conn net.Conn) {
	t.Helper()

	br := bufio.NewReader(conn)
	send := func(v map[string]any) {
		b, err := json.Marshal(v)
		if err != nil {
			t.Error(err)

			return
		}

		_, _ = fmt.Fprintf(conn, "Content-Length: %d\r\n\r\n%s", len(b), b)
	}

	for {
		data, err := readMessage(br)
		if err != nil {
			return
		}

		var r struct {
			Command   string          `json:"command"`
			Arguments json.RawMessage `json:"arguments"`
			Seq       int             `json:"seq"`
		}

		_ = json.Unmarshal(data, &r)

		switch r.Command {
		case "fail":
			send(map[string]any{"type": "response", "request_seq": r.Seq, "command": r.Command, "success": false, "message": "no good"})
		case "stopme":
			send(map[string]any{"type": "event", "event": "stopped", "body": map[string]any{"n": 1}})
			send(map[string]any{"type": "event", "event": "stopped", "body": map[string]any{"n": 2}})
			send(map[string]any{"type": "response", "request_seq": r.Seq, "command": r.Command, "success": true})
		case "reverse":
			send(map[string]any{"seq": 99, "type": "request", "command": "runInTerminal"})
			send(map[string]any{"type": "response", "request_seq": r.Seq, "command": r.Command, "success": true})
		default:
			send(map[string]any{"type": "response", "request_seq": r.Seq, "command": r.Command, "success": true, "body": r.Arguments})
		}
	}
}

func pair(t *testing.T, onEvent func(Event)) *Client {
	t.Helper()

	a, b := net.Pipe()

	go serve(t, b)

	c := New(a, onEvent)
	t.Cleanup(c.Close)

	return c
}

func TestCallDecodesTheBody(t *testing.T) {
	c := pair(t, nil)

	var out struct {
		X int `json:"x"`
	}

	if err := c.Call(context.Background(), "echo", map[string]int{"x": 7}, &out); err != nil || out.X != 7 {
		t.Fatalf("out = %+v, err = %v", out, err)
	}
}

func TestCallReportsTheAdaptersMessage(t *testing.T) {
	c := pair(t, nil)

	err := c.Call(context.Background(), "fail", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "no good") {
		t.Fatalf("err = %v", err)
	}
}

func TestEventsArriveInOrderAndMayCallBack(t *testing.T) {
	var (
		mu  sync.Mutex
		got []int
	)

	var c *Client

	done := make(chan struct{})

	c = pair(t, func(e Event) {
		var b struct {
			N int `json:"n"`
		}

		_ = json.Unmarshal(e.Body, &b)

		// A handler that makes a call must not deadlock the client.
		_ = c.Call(context.Background(), "echo", nil, nil)

		mu.Lock()

		got = append(got, b.N)

		n := len(got)
		mu.Unlock()

		if n == 2 {
			close(done)
		}
	})

	if err := c.Call(context.Background(), "stopme", nil, nil); err != nil {
		t.Fatal(err)
	}

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("events not delivered")
	}

	mu.Lock()
	defer mu.Unlock()

	if got[0] != 1 || got[1] != 2 {
		t.Fatalf("order = %v", got)
	}
}

func TestReverseRequestsAreDeclined(t *testing.T) {
	c := pair(t, nil)

	if err := c.Call(context.Background(), "reverse", nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestCallsFailOnceTheConnectionEnds(t *testing.T) {
	a, b := net.Pipe()
	c := New(a, nil)

	_ = b.Close()

	select {
	case <-c.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the client did not notice")
	}

	if err := c.Call(context.Background(), "echo", nil, nil); err == nil {
		t.Fatal("a call on a closed connection should fail")
	}
}

func TestCallHonoursItsContext(t *testing.T) {
	a, b := net.Pipe() // reads the request, never answers

	go func() { _, _ = io.Copy(io.Discard, b) }()

	c := New(a, nil)

	t.Cleanup(c.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	if err := c.Call(ctx, "echo", nil, nil); err == nil {
		t.Fatal("want a deadline error")
	}
}

func TestAPanickingEventCallbackKeepsTheRest(t *testing.T) {
	var got []string

	c := &Client{evQ: []Event{{Name: "bad"}, {Name: "good"}}, onEvent: func(e Event) {
		if e.Name == "bad" {
			panic("boom")
		}

		got = append(got, e.Name)
	}}
	c.drain()

	if len(got) != 1 || got[0] != "good" {
		t.Errorf("delivered %v, want [good]", got)
	}
}
