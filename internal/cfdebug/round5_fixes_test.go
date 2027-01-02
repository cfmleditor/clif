package cfdebug

import (
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/jdwp"
)

func TestRound5_ResumeHeldSuspendAllResumesEveryStoppedEntry(t *testing.T) {
	t.Parallel()

	l, err := net.Listen("tcp", "127.0.0.1:0") //nolint:noctx // test listener
	if err != nil {
		t.Fatal(err)
	}

	type resumeCall struct {
		vm     bool
		thread uint64
	}

	calls := make(chan resumeCall, 8)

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
			case hdr[9] == 1 && hdr[10] == 7: // VirtualMachine.IDSizes
				for range 5 {
					data = binary.BigEndian.AppendUint32(data, 8)
				}
			case hdr[9] == 1 && hdr[10] == 9: // VirtualMachine.Resume
				calls <- resumeCall{vm: true}
			case hdr[9] == 11 && hdr[10] == 3: // ThreadReference.Resume
				calls <- resumeCall{thread: binary.BigEndian.Uint64(body)}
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

	// Simulate thread 10 held by SuspendEventThread (e.g. Pause) and thread 20 held
	// by SuspendAll: continuing thread 20 must resume BOTH entries so thread 10's
	// suspend count does not leak.
	s := &Session{
		conn: conn,
		stopped: []*stopped{
			{thread: 10, policy: jdwp.SuspendEventThread},
			{thread: 20, policy: jdwp.SuspendAll},
		},
	}

	if err := s.Continue(20); err != nil {
		t.Fatalf("Continue(20): %v", err)
	}

	var gotThread, gotVM bool

	for range 2 {
		select {
		case c := <-calls:
			if c.vm {
				gotVM = true
			} else if c.thread == 10 {
				gotThread = true
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("expected both ThreadReference.Resume(10) and VirtualMachine.Resume, got thread=%v vm=%v", gotThread, gotVM)
		}
	}

	if !gotThread || !gotVM {
		t.Fatalf("expected both ThreadReference.Resume(10) and VirtualMachine.Resume, got thread=%v vm=%v", gotThread, gotVM)
	}
}
