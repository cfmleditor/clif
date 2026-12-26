// Package mcp serves a CFML workspace over the Model Context Protocol, so an
// assistant can ask questions about a codebase instead of grepping for them:
// its structure from a code map, and the checks the CLI runs (unresolved calls,
// references, lint).
//
// It writes nothing. The map tools query an already-built map, and the task
// tools parse source and report. The one tool that runs another program, lint,
// is offered only when the server is started with it switched on. A server that
// can only answer questions is one that can be pointed at a production checkout
// without a conversation about blast radius.
//
// The transport is JSON-RPC 2.0 over stdio with newline-delimited messages, which
// is what MCP specifies. That is deliberately not the Content-Length framing the
// LSP side of this binary uses; the two protocols are not the same wire format and
// sharing the jsonrpc2 package between them would mean one of them being subtly
// wrong.
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/cfmleditor/clif/internal/codemap/store"
	cflog "github.com/cfmleditor/clif/internal/log"
)

// protocolVersion is the MCP revision this server implements. A client asking for
// a different one still gets served: the tool surface here is the stable part of
// the protocol and has not changed across revisions, so refusing would break
// clients for no benefit.
const protocolVersion = "2025-06-18"

// Explainer traces how a call site resolved. It is supplied by the caller rather
// than built here, because it needs the whole workspace config and resolver chain
// and this package should not grow a second copy of that wiring.
type Explainer func(file string, line int, match string) (string, error)

// Unresolver reports the calls under paths that do not resolve. limit caps the
// list it returns; the result says how many there were in all.
type Unresolver func(paths []string, globalDefs bool, limit int) (any, error)

// RefFinder finds the references to a component (a dot-path) or a function (a
// bare name) under paths.
type RefFinder func(target string, paths []string, limit int) (any, error)

// Linter runs lint over paths.
type Linter func(paths []string, limit int) (any, error)

// Outliner extracts a file's component declaration, properties, and function signatures.
type Outliner func(file string) (any, error)

// TypeHierarchyFinder returns supertypes and subtypes for a component file.
type TypeHierarchyFinder func(file string) (any, error)

// DocsLookup searches or retrieves embedded CFML tag, function, and member docs.
type DocsLookup func(name, query, kind string, limit int) (any, error)

// StructureChecker reports tag-structure and duplicate-argument diagnostics.
type StructureChecker func(paths []string, limit int) (any, error)

// RouteResolver resolves a framework route string using .clif.json's routes
// config, as written in file, which may be empty.
type RouteResolver func(route, file string) (any, error)

// FormatChecker checks whether CFML files would change under `clif format` without writing.
type FormatChecker func(paths []string, includeDiff bool, limit int) (any, error)

// SnippetReader reads a bounded, line-numbered source snippet around line (1-based)
// from a workspace-confined file. Used by explore to inline source beside graph context.
type SnippetReader func(file string, line int, maxLines int) (string, error)

// LiveExplorer answers explore queries when no code map is loaded, combining
// live outline, source snippet, and references in a single call.
type LiveExplorer func(query string, includeSource bool) (any, error)

// Server answers MCP requests. Like Explain, every hook is supplied by the
// caller, since each needs the workspace config and resolver chain.
type Server struct {
	// Store is the code map. When nil the map tools are not advertised: the
	// task tools need no map, and a server started without one still has them.
	Store   *store.Store
	Name    string
	Version string

	// AllowedTools, when non-empty, restricts both the advertised tools/list
	// menu and callable tools in tools/call to the named tools.
	AllowedTools []string

	// Each hook is optional. When one is nil its tool is not advertised, so a
	// client sees the tools that actually work rather than one that always errors.
	Explain       Explainer
	Unresolved    Unresolver
	FindRefs      RefFinder
	Lint          Linter
	Outline       Outliner
	TypeHierarchy TypeHierarchyFinder
	LookupDocs    DocsLookup
	Structure     StructureChecker
	ResolveRoute  RouteResolver
	CheckFormat   FormatChecker
	ReadSnippet   SnippetReader
	LiveExplore   LiveExplorer
	// Debug drives a debugger attached to a running CFML server. It runs code's
	// worth of trust (breakpoints, stepping, reading and setting variables in a
	// live server), so a server offers it only when asked (--allow-debug). The
	// arguments are the tool's own (see debugTool).
	Debug         func(args json.RawMessage) (any, error)
	CloseDebug    func()
	SyncStatus    func() map[string]any
	ConfigSummary func() (any, error)

	// dispatchMu serializes request dispatch with graceful shutdown (WaitIdle),
	// so closing Store/daemon/debug on a signal never races an active tool call.
	dispatchMu sync.Mutex
	stopped    bool
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// JSON-RPC error codes, as the specification names them.
const (
	codeParse         = -32700
	codeInvalidReq    = -32600
	codeMethodMissing = -32601
	codeInvalidParams = -32602
	codeInternal      = -32603
)

const maxMCPLineBytes = 16 << 20

var errLineTooLong = errors.New("request line exceeds maximum size")

// readBoundedLine reads up to '\n' from r, refusing lines longer than limit
// bytes so an unterminated or oversized payload cannot exhaust memory. When
// limit is exceeded, the remainder of the line is drained up to '\n' or EOF.
func readBoundedLine(r *bufio.Reader, limit int) ([]byte, error) {
	var buf []byte

	for {
		frag, err := r.ReadSlice('\n')
		if len(buf)+len(frag) > limit {
			for errors.Is(err, bufio.ErrBufferFull) {
				_, err = r.ReadSlice('\n')
			}

			if err != nil && !errors.Is(err, io.EOF) {
				return nil, err
			}

			return nil, errLineTooLong
		}

		buf = append(buf, frag...)
		if !errors.Is(err, bufio.ErrBufferFull) {
			return buf, err
		}
	}
}

// Serve reads requests until the input ends.
//
// A notification — a request with no id — gets no reply, not even an error. That
// is not a nicety: a client that sent notifications/initialized and received a
// response for it would see an unsolicited message with a null id and, depending
// on the client, drop the connection.
func (s *Server) Serve(in io.Reader, out io.Writer) error {
	return s.ServeContext(context.Background(), in, out)
}

// ServeContext reads requests until the input ends or ctx is cancelled. Once
// ctx is cancelled, no further requests are dispatched even if a line arrives
// after cancellation; callers should call WaitIdle before closing resources
// shared with tool handlers.
func (s *Server) ServeContext(ctx context.Context, in io.Reader, out io.Writer) error {
	reader := bufio.NewReaderSize(in, 1<<20)
	writer := bufio.NewWriter(out)
	enc := json.NewEncoder(writer)

	for {
		line, err := readBoundedLine(reader, maxMCPLineBytes)

		if ctx != nil {
			select {
			case <-ctx.Done():
				return nil
			default:
			}
		}

		if errors.Is(err, errLineTooLong) {
			resp := &response{
				JSONRPC: "2.0", ID: json.RawMessage("null"),
				Error: &rpcError{codeParse, err.Error()},
			}
			if writeErr := send(enc, writer, resp); writeErr != nil {
				return writeErr
			}

			continue
		}

		if strings.TrimSpace(string(line)) != "" {
			if writeErr := s.handleLineContext(ctx, line, enc, writer); writeErr != nil {
				return writeErr
			}
		}

		if err != nil {
			if errors.Is(err, io.EOF) {
				return writer.Flush()
			}

			return fmt.Errorf("reading request: %w", err)
		}
	}
}

// WaitIdle stops further request dispatch and blocks until any in-flight
// request completes, however long that is. Pair with a cancelled ServeContext before closing Store,
// daemon, or debug handles.
func (s *Server) WaitIdle() {
	s.dispatchMu.Lock()
	s.stopped = true
	s.dispatchMu.Unlock()
}

func (s *Server) handleLine(line []byte, enc *json.Encoder, writer *bufio.Writer) error {
	return s.handleLineContext(context.Background(), line, enc, writer)
}

func (s *Server) handleLineContext(ctx context.Context, line []byte, enc *json.Encoder, writer *bufio.Writer) error {
	s.dispatchMu.Lock()
	defer s.dispatchMu.Unlock()

	if s.stopped {
		return nil
	}

	if ctx != nil {
		select {
		case <-ctx.Done():
			return nil
		default:
		}
	}

	var req request

	if err := json.Unmarshal(line, &req); err != nil {
		return send(enc, writer, &response{
			JSONRPC: "2.0", ID: json.RawMessage("null"),
			Error: &rpcError{codeParse, "malformed JSON: " + err.Error()},
		})
	}

	if len(req.ID) == 0 {
		// Notification: act on it, answer nothing.
		return nil
	}

	result, rpcErr := s.dispatchRecovering(req.Method, req.Params)

	return send(enc, writer, &response{JSONRPC: "2.0", ID: req.ID, Result: result, Error: rpcErr})
}

// dispatchRecovering is dispatch with a panic in a tool turned into that
// request's error: let go, it took the whole session with it.
func (s *Server) dispatchRecovering(method string, params json.RawMessage) (result any, rpcErr *rpcError) {
	defer func() {
		if r := recover(); r != nil {
			cflog.Recovered(nil, "mcp request "+method, r)

			result, rpcErr = nil, &rpcError{codeInternal, fmt.Sprintf("internal error: %v", r)}
		}
	}()

	return s.dispatch(method, params)
}

func send(enc *json.Encoder, writer *bufio.Writer, r *response) error {
	if err := enc.Encode(r); err != nil {
		return fmt.Errorf("writing response: %w", err)
	}

	return writer.Flush()
}

func (s *Server) instructions() string {
	offered := s.tools()
	has := make(map[string]bool, len(offered))
	allReadOnly := true

	for _, t := range offered {
		has[t.Name] = true
		if ro, ok := t.Annotations["readOnlyHint"].(bool); !ok || !ro {
			allReadOnly = false
		}
	}

	var clauses []string

	if has["explore"] {
		clauses = append(clauses, "explore returns symbol metadata, source snippets, and callers/callees in one call")
	}

	switch {
	case has["find_unresolved_calls"] && has["explain_call"]:
		clauses = append(clauses, "find_unresolved_calls reports calls that do not resolve and explain_call says why one did or did not")
	case has["find_unresolved_calls"]:
		clauses = append(clauses, "find_unresolved_calls reports calls that do not resolve")
	case has["explain_call"]:
		clauses = append(clauses, "explain_call says why a call did or did not resolve")
	}

	workspaceClauses := []struct {
		name   string
		clause string
	}{
		{"find_references", "find_references finds the uses of a component or function"},
		{"get_outline", "get_outline lists a file's component header, properties and function signatures without reading the whole file"},
		{"get_type_hierarchy", "get_type_hierarchy shows supertypes and subtypes"},
		{"lookup_docs", "lookup_docs queries embedded CFML tag/function docs"},
		{"check_structure", "check_structure checks tag structure and duplicate arguments"},
		{"resolve_route", "resolve_route resolves configured framework routes"},
		{"check_format", "check_format previews formatting changes without writing"},
		{"lint", "lint runs the linter over files or directories"},
		{"debug", "debug attaches to a running CFML server to set breakpoints, step, and inspect or edit live variables (always detach when done)"},
	}

	for _, wc := range workspaceClauses {
		if has[wc.name] {
			clauses = append(clauses, wc.clause)
		}
	}

	var parts []string

	if len(clauses) > 0 {
		prefix := "CFML workspace tools: "
		if allReadOnly {
			prefix = "Read-only CFML workspace tools: "
		}

		parts = append(parts, prefix+strings.Join(clauses, "; ")+".")
	}

	hasMapTool := false

	for _, mt := range mapTools {
		if has[mt.Name] {
			hasMapTool = true

			break
		}
	}

	switch {
	case s.Store != nil && hasMapTool:
		lead := "A structural map is loaded: "
		if len(parts) > 0 {
			lead = "A structural map is loaded too: "
		}

		mapNote := lead + "every function and file, and the calls, " +
			"instantiations, inheritance and includes between them."
		if has["search_symbols"] && (has["get_callers"] || has["get_callees"]) {
			mapNote += " Search for a symbol, then follow callers and callees rather than reading whole files."
		}

		if has["get_stats"] {
			mapNote += " Unreachable code is kept and labelled, not dropped — check get_stats " +
				"for how many call sites went unresolved before treating an empty caller list as proof of dead code."
		}

		parts = append(parts, mapNote)
	case s.Store == nil:
		if len(s.AllowedTools) == 0 {
			parts = append(parts, "No code map is loaded, so the structural tools (search_symbols, "+
				"get_callers and the rest) are not offered: build one with "+
				"`clif graph --db <file> <dir>` and start this server with --db <file>.")
		} else if allowedMap := s.allowedMapToolNames(); len(allowedMap) > 0 {
			parts = append(parts, "No code map is loaded, so the allowed structural tools ("+
				strings.Join(allowedMap, ", ")+") are not offered: build one with "+
				"`clif graph --db <file> <dir>` and start this server with --db <file>.")
		}
	}

	if len(parts) == 0 {
		return "No CFML tools are enabled in this server configuration."
	}

	return strings.Join(parts, " ")
}

func (s *Server) allowedMapToolNames() []string {
	allow := make(map[string]struct{}, len(s.AllowedTools))
	for _, name := range s.AllowedTools {
		allow[strings.ToLower(strings.TrimSpace(name))] = struct{}{}
	}

	var names []string

	for _, mt := range mapTools {
		if _, ok := allow[strings.ToLower(mt.Name)]; ok {
			names = append(names, mt.Name)
		}
	}

	return names
}

func (s *Server) dispatch(method string, params json.RawMessage) (any, *rpcError) {
	switch method {
	case "initialize":
		return map[string]any{
			"protocolVersion": protocolVersion,
			"capabilities": map[string]any{
				"tools":     map[string]any{"listChanged": false},
				"resources": map[string]any{"subscribe": false, "listChanged": false},
				"prompts":   map[string]any{"listChanged": false},
			},
			"serverInfo":   map[string]any{"name": s.Name, "version": s.Version},
			"instructions": s.instructions(),
		}, nil

	case "ping":
		return map[string]any{}, nil

	case "tools/list":
		return map[string]any{"tools": s.tools()}, nil

	case "tools/call":
		return s.callTool(params)

	case "resources/list":
		return map[string]any{"resources": s.resources()}, nil

	case "resources/read":
		return s.readResource(params)

	case "prompts/list":
		return map[string]any{"prompts": s.prompts()}, nil

	case "prompts/get":
		return s.getPrompt(params)

	default:
		return nil, &rpcError{codeMethodMissing, "unknown method: " + method}
	}
}
