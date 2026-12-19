package server

import (
	"testing"
	"time"
)

// Exit ends the session at once, through OnExit, with the code the protocol
// gives it: 0 after shutdown, 1 without. The server used to stop its work and
// wait for the editor to close the stream, so a process whose stdin stayed
// open after exit (the protocol does not ask the editor to close it) ran on.
func TestExitEndsTheSessionWithTheProtocolsCode(t *testing.T) {
	for _, tc := range []struct {
		name     string
		shutdown bool
		want     int
	}{
		{"after shutdown", true, 0},
		{"without shutdown", false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exited := make(chan int, 1)

			var srv *Server

			peer := servePipe(t, func(s *Server) {
				srv = s
				s.OnExit = func(code int) { exited <- code }
			})

			if _, ok := srv.ExitCode(); ok {
				t.Fatal("ExitCode reports an exit before one was sent")
			}

			writeFrame(t, peer, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"capabilities": map[string]any{}}})
			responseTo(t, peer, 1)

			if tc.shutdown {
				writeFrame(t, peer, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "shutdown"})
				responseTo(t, peer, 2)
			}

			writeFrame(t, peer, map[string]any{"jsonrpc": "2.0", "method": "exit"})

			select {
			case code := <-exited:
				if code != tc.want {
					t.Errorf("OnExit(%d), want %d", code, tc.want)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("exit did not end the session")
			}

			if code, ok := srv.ExitCode(); !ok || code != tc.want {
				t.Errorf("ExitCode() = %d, %v, want %d, true", code, ok, tc.want)
			}
		})
	}
}
