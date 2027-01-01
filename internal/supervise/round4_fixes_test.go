package supervise

import (
	"context"
	"testing"
	"time"

	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
)

func TestRound4_ServerCallIDRewrittenAcrossRestarts(t *testing.T) {
	t.Parallel()

	s := &supervisor{
		docs:          map[string]*document{},
		editorPending: map[jsonrpc2.ID]string{},
		serverPending: map[jsonrpc2.ID]pendingServerCall{},
		registered:    map[string]bool{},
		registering:   map[jsonrpc2.ID][]string{},
		configuring:   map[jsonrpc2.ID]bool{},
		gen:           1,
	}

	origID := jsonrpc2.NewNumberID(1)
	call1 := jsonrpc2.NewCall(origID, protocol.MethodWorkspaceConfiguration, jsonrpc2.RawMessage(`{"items":[{"section":"clif"}]}`))

	out1, _, _ := s.routeFromChild(call1, 1)

	c1, ok := out1.(*jsonrpc2.Call)
	if !ok {
		t.Fatalf("expected *jsonrpc2.Call, got %T", out1)
	}

	// Simulate child restart to gen 2 issuing the same numeric ID 1.
	s.mu.Lock()
	s.gen = 2
	s.serverPending = map[jsonrpc2.ID]pendingServerCall{}
	s.mu.Unlock()

	call2 := jsonrpc2.NewCall(origID, protocol.MethodWorkspaceConfiguration, jsonrpc2.RawMessage(`{"items":[{"section":"clif"}]}`))
	out2, _, _ := s.routeFromChild(call2, 2)

	c2, ok := out2.(*jsonrpc2.Call)
	if !ok {
		t.Fatalf("expected *jsonrpc2.Call, got %T", out2)
	}

	if c1.ID() == c2.ID() {
		t.Fatalf("expected distinct wire IDs across generations, both got %v", c1.ID())
	}

	// Late response for dead child 1 must NOT be delivered to child 2.
	lateResp := jsonrpc2.NewResponse(c1.ID(), jsonrpc2.RawMessage(`[{}]`), nil)
	if forwarded, _, _ := s.fromEditor(lateResp); forwarded != nil {
		t.Fatalf("expected late response to gen 1 to be dropped, got %v", forwarded)
	}

	// Response for live child 2 must be translated back to origID (1).
	liveResp := jsonrpc2.NewResponse(c2.ID(), jsonrpc2.RawMessage(`[{}]`), nil)
	forwarded, _, _ := s.fromEditor(liveResp)

	resp, ok := forwarded.(*jsonrpc2.Response)
	if !ok || resp.ID() != origID {
		t.Fatalf("expected response translated back to %v, got %#v", origID, forwarded)
	}
}

func TestRound4_ContextCancelDuringReplayInitializeKillsChildAndExits(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	edOurs, edTheirs := jsonrpc2.NewChannelStreamPair(16)
	starts := 0

	done := make(chan int, 1)
	go func() {
		done <- Run(ctx, Options{
			Editor:        edOurs,
			ReplayTimeout: 10 * time.Second,
			ExitGrace:     200 * time.Millisecond,
			Start: func() (Child, error) {
				starts++
				if starts == 1 {
					return startFake(behaviour{}), nil
				}
				// Second child hangs initialize forever.
				return startFake(behaviour{hangInit: true}), nil
			},
		})
	}()

	// Initialize first child, then crash it so supervisor enters replayInitialize on child 2.
	if _, err := edTheirs.Write(ctx, jsonrpc2.NewCall(jsonrpc2.NewNumberID(1), protocol.MethodInitialize, jsonrpc2.RawMessage(`{}`))); err != nil {
		t.Fatal(err)
	}

	// Wait for initialize response.
	for {
		msg, _, err := edTheirs.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}

		if r, ok := msg.(*jsonrpc2.Response); ok && r.ID() == jsonrpc2.NewNumberID(1) {
			break
		}
	}

	// Trigger crash on child 1.
	_, _ = edTheirs.Write(ctx, jsonrpc2.NewCall(jsonrpc2.NewNumberID(2), "test/crash", jsonrpc2.RawMessage(`{}`)))

	// Give supervisor a moment to start child 2 and block in replayInitialize, then cancel ctx.
	time.Sleep(50 * time.Millisecond)
	cancel()

	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("expected exit code 0 on ctx cancel, got %d", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run hung after ctx cancellation during replayInitialize")
	}
}
