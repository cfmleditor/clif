package cfdebug

import (
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/jdwp"
)

// resumedThreads is a JVM that answers the handshake, ID sizes and event requests, accepts any
// other command, and sends the thread of each ThreadReference.Resume.
func resumedThreads(t *testing.T) (*jdwp.Conn, <-chan uint64) {
	t.Helper()

	l, err := net.Listen("tcp", "127.0.0.1:0") //nolint:noctx // a test's own listener
	if err != nil {
		t.Fatal(err)
	}

	resumed := make(chan uint64, 4)

	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}

		defer func() { _ = c.Close() }()

		hello := make([]byte, len("JDWP-Handshake"))
		_, _ = io.ReadFull(c, hello)
		_, _ = c.Write(hello)

		for {
			hdr := make([]byte, 11)
			if _, err := io.ReadFull(c, hdr); err != nil {
				return
			}

			body := make([]byte, binary.BigEndian.Uint32(hdr)-11)
			_, _ = io.ReadFull(c, body)

			var data []byte

			switch {
			case hdr[9] == 1 && hdr[10] == 7: // IDSizes: five of 8 bytes
				for range 5 {
					data = binary.BigEndian.AppendUint32(data, 8)
				}
			case hdr[9] == 11 && hdr[10] == 3:
				resumed <- binary.BigEndian.Uint64(body)
			case hdr[9] == 15 && hdr[10] == 1: // EventRequest.Set: the request's id
				data = binary.BigEndian.AppendUint32(data, 9)
			}

			out := binary.BigEndian.AppendUint32(nil, uint32(11+len(data)))
			out = append(out, hdr[4:8]...)
			out = append(out, 0x80, 0, 0)
			_, _ = c.Write(append(out, data...))
		}
	}()

	conn, err := jdwp.Dial(t.Context(), l.Addr().String(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		_ = conn.Close()
		_ = l.Close()
	})

	return conn, resumed
}

// The server holds the thread an event is about until it is resumed. A panic
// handling the event ended the process; recovered and nothing more, it would
// leave that request hanging.
func TestAPanicHandlingAnEventLetsItsThreadGo(t *testing.T) {
	conn, resumed := resumedThreads(t)
	s := &Session{conn: conn, stopped: []*stopped{{thread: 42}, {thread: 7}}}
	es := &jdwp.EventSet{SuspendPolicy: jdwp.SuspendEventThread, Events: []jdwp.Event{{Thread: 42}}}

	s.handled(es, func(*jdwp.EventSet) {
		s.mu.Lock()
		defer s.mu.Unlock()

		panic("boom")
	})

	select {
	case th := <-resumed:
		if th != 42 {
			t.Errorf("resumed thread %d, want 42", th)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the thread was not resumed")
	}

	if got := s.Stopped(); len(got) != 1 {
		t.Errorf("%d threads are listed as stopped, want the other one alone", len(got))
	}
}

func TestAPanickingEventCallbackKeepsTheRest(t *testing.T) {
	var got []string

	s := &Session{opts: Options{OnEvent: func(e Event) {
		if e.Message == "bad" {
			panic("boom")
		}

		got = append(got, e.Message)
	}}, emitWake: make(chan struct{}, 1)}

	s.emit(Event{Kind: EventMessage, Message: "bad"})
	s.emit(Event{Kind: EventMessage, Message: "good"})
	s.drainEvents()

	if len(got) != 1 || got[0] != "good" {
		t.Errorf("delivered %v, want [good]", got)
	}
}
