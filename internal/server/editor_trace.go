package server

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"time"

	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
)

// Trace levels, as the editor sets them (initialize's trace, $/setTrace).
const (
	traceOff int32 = iota
	traceMessages
	traceVerbose
)

// maxTraceVerbose bounds the result a verbose trace carries: a semantic
// tokens array or a workspace symbol list can be megabytes.
const maxTraceVerbose = 4096

func traceLevelOf(v protocol.TraceValue) int32 {
	switch v {
	case protocol.TraceValueMessages:
		return traceMessages
	case protocol.TraceValueVerbose:
		return traceVerbose
	default:
		return traceOff
	}
}

// handleSetTrace sets the trace level the editor asks for ($/setTrace), as
// its trace setting changes.
func (s *Server) handleSetTrace(rawParams []byte) {
	var params protocol.SetTraceParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return
	}

	s.traceLevel.Store(traceLevelOf(params.Value))
}

// logTrace reports a handled message to an editor tracing the server
// ($/logTrace), with what only the server knows: how long it took to answer,
// and for which document. The editor logs the messages themselves; with
// verbose, the result or error is added, cut to maxTraceVerbose.
//
// Off unless the editor turned it on: a trace is a notification per message,
// keystrokes included.
func (s *Server) logTrace(req *jsonrpc2.Request, result any, err error, elapsed time.Duration) {
	level := s.traceLevel.Load()
	if level == traceOff {
		return
	}

	switch req.Method() {
	case protocol.MethodSetTrace, protocol.MethodLogTrace, protocol.MethodCancelRequest, protocol.MethodExit:
		return
	}

	kind := "notification"
	if req.IsCall() {
		kind = fmt.Sprintf("request %s", req.ID())
	}

	message := fmt.Sprintf("Handled %s '%s' in %s", kind, req.Method(), elapsed.Round(time.Microsecond))
	if doc := docOf(req.Params()); doc != "" {
		message += " for " + doc
	}

	params := &protocol.LogTraceParams{Message: message}

	if level == traceVerbose {
		var verbose string

		switch {
		case err != nil:
			verbose = "Error: " + err.Error()
		case req.IsCall():
			b, mErr := json.Marshal(result)
			if mErr != nil {
				verbose = "Result not encoded: " + mErr.Error()
			} else {
				verbose = "Result: " + truncateTrace(string(b))
			}
		}

		if verbose != "" {
			params.Verbose = &verbose
		}
	}

	s.notify(context.Background(), protocol.MethodLogTrace, params)
}

func truncateTrace(s string) string {
	if len(s) <= maxTraceVerbose {
		return s
	}

	return fmt.Sprintf("%s… (%d bytes)", s[:maxTraceVerbose], len(s))
}
