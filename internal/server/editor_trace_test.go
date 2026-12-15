package server

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"strconv"
	"strings"
	"testing"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// tracesUntil reads the stream until the response to id, and answers the
// $/logTrace messages the server sent before it.
func tracesUntil(t *testing.T, peer *rawPeer, id int) []protocol.LogTraceParams {
	t.Helper()

	var traces []protocol.LogTraceParams

	for {
		frame, err := peer.readFrame()
		if err != nil {
			t.Fatalf("reading the response to %d: %v", id, err)
		}

		var msg struct {
			ID     jsontext.Value          `json:"id"`
			Method string                  `json:"method"`
			Params protocol.LogTraceParams `json:"params"`
		}

		if err := json.Unmarshal(frame, &msg, json.RejectUnknownMembers(false)); err != nil {
			t.Fatal(err)
		}

		if msg.Method == protocol.MethodLogTrace {
			traces = append(traces, msg.Params)
		}

		if msg.Method == "" && string(msg.ID) == strconv.Itoa(id) {
			return traces
		}
	}
}

// The server traces what it handled only while the editor asks it to, at the
// level it asks for: off by default, the method, request and document with
// "messages", and the result too with "verbose".
func TestTheServerTracesAtTheEditorsLevel(t *testing.T) {
	docURI := uri.File("/ws/a.cfm")
	peer := servePipe(t, func(s *Server) { s.setDocument(docURI, "<cfset x = 1>\n") })

	request := func(id int) []protocol.LogTraceParams {
		writeFrame(t, peer, map[string]any{
			"jsonrpc": "2.0", "id": id, "method": protocol.MethodTextDocumentFoldingRange,
			"params": protocol.FoldingRangeParams{TextDocument: protocol.TextDocumentIdentifier{URI: docURI}},
		})

		return tracesUntil(t, peer, id)
	}

	setTrace := func(v protocol.TraceValue) {
		writeFrame(t, peer, map[string]any{"jsonrpc": "2.0", "method": protocol.MethodSetTrace, "params": protocol.SetTraceParams{Value: v}})
	}

	if got := request(1); len(got) != 0 {
		t.Fatalf("traced with tracing off: %+v", got)
	}

	setTrace(protocol.TraceValueMessages)

	got := request(2)
	if len(got) != 1 || !strings.Contains(got[0].Message, "request 2 '"+protocol.MethodTextDocumentFoldingRange+"'") ||
		!strings.Contains(got[0].Message, "a.cfm") || got[0].Verbose != nil {
		t.Fatalf("messages trace: %+v", got)
	}

	setTrace(protocol.TraceValueVerbose)

	if got := request(3); len(got) != 1 || got[0].Verbose == nil || !strings.HasPrefix(*got[0].Verbose, "Result: ") {
		t.Fatalf("verbose trace: %+v", got)
	}

	setTrace(protocol.TraceValueOff)

	if got := request(4); len(got) != 0 {
		t.Fatalf("traced after tracing was turned off: %+v", got)
	}
}
