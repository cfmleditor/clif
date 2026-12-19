package server

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// pickerSession is an editor talking to a server over a pipe, as Zed does: it
// opens documents, moves the cursor by asking for code actions, and runs
// commands from its picker, with no arguments. A goroutine reads everything
// the server sends, so a notification the server writes while the test is
// writing (diagnostics, on a close) cannot block both ends of the pipe.
type pickerSession struct {
	t         *testing.T
	peer      *rawPeer
	next      int
	writeMu   sync.Mutex
	responses chan map[string]jsontext.Value

	mu sync.Mutex
	// requests are what the server sent the editor, by method.
	requests map[string][]jsontext.Value
}

func newPickerSession(t *testing.T, dir string) *pickerSession {
	t.Helper()

	p := &pickerSession{
		t:         t,
		peer:      servePipe(t, func(s *Server) { s.addWorkspaceRoot(dir) }),
		responses: make(chan map[string]jsontext.Value, 16),
		requests:  map[string][]jsontext.Value{},
	}

	go p.read()

	return p
}

func (p *pickerSession) read() {
	for {
		frame, err := p.peer.readFrame()
		if err != nil {
			close(p.responses)

			return
		}

		var msg map[string]jsontext.Value
		if json.Unmarshal(frame, &msg) != nil {
			continue
		}

		m, fromServer := msg["method"]
		if !fromServer {
			p.responses <- msg

			continue
		}

		var name string

		_ = json.Unmarshal(m, &name)

		p.mu.Lock()
		p.requests[name] = append(p.requests[name], msg["params"])
		p.mu.Unlock()

		// A window/showDocument waits for its reply.
		if reqID, isRequest := msg["id"]; isRequest {
			p.write(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"success": true}})
		}
	}
}

func (p *pickerSession) write(v any) {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()

	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}

	_, _ = fmt.Fprintf(p.peer.conn, "Content-Length: %d\r\n\r\n%s", len(b), b)
}

// sent is what the server has sent the editor as method so far.
func (p *pickerSession) sent(method string) []jsontext.Value {
	p.mu.Lock()
	defer p.mu.Unlock()

	return slices.Clone(p.requests[method])
}

// request sends method and waits for its answer.
func (p *pickerSession) request(method string, params any) (result, errMsg jsontext.Value) {
	p.t.Helper()

	p.next++
	id := strconv.Itoa(p.next)

	p.write(map[string]any{"jsonrpc": "2.0", "id": p.next, "method": method, "params": params})

	for msg := range p.responses {
		if string(msg["id"]) == id {
			return msg["result"], msg["error"]
		}
	}

	p.t.Fatalf("the connection closed before the answer to %s", method)

	return nil, nil
}

func (p *pickerSession) notify(method string, params any) {
	p.write(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func (p *pickerSession) open(docURI uri.URI, text string) {
	p.t.Helper()
	p.notify(protocol.MethodTextDocumentDidOpen, protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{URI: docURI, LanguageID: "cfml", Version: 1, Text: text},
	})
}

// cursor moves the cursor as Zed shows it: a code action request at it.
func (p *pickerSession) cursor(docURI uri.URI, line, char uint32) {
	p.t.Helper()

	at := protocol.Position{Line: line, Character: char}
	p.request(protocol.MethodTextDocumentCodeAction, protocol.CodeActionParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
		Range:        protocol.Range{Start: at, End: at},
	})
}

// pick runs command as a picker does, with no arguments.
func (p *pickerSession) pick(command string) (result, errMsg string) {
	p.t.Helper()

	res, e := p.request(protocol.MethodWorkspaceExecuteCommand, protocol.ExecuteCommandParams{Command: command})

	return string(res), string(e)
}

func writeTestFile(t *testing.T, path, text string) uri.URI {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}

	return cfpath.ToURI(path)
}

// Zed's command picker runs a command with no arguments. A document command
// takes the document and line the cursor is on, as the editor's requests
// last showed them.
func TestAPickedCommandWorksWhereTheCursorIs(t *testing.T) {
	dir := t.TempDir()
	text := "component {\n  function a() {\n    var u = new models.User();\n    u.save();\n  }\n}\n"
	docURI := writeTestFile(t, filepath.Join(dir, "svc", "Orders.cfc"), text)
	userURI := writeTestFile(t, filepath.Join(dir, "models", "User.cfc"), "component { function save() {} }\n")

	p := newPickerSession(t, dir)
	p.open(docURI, text)
	p.cursor(docURI, 3, 6)

	result, errMsg := p.pick("clif.explainCall")
	if errMsg != "" || !strings.Contains(result, "save") {
		t.Errorf("explainCall from the picker should explain line 4's u.save(); got %s %s", result, errMsg)
	}

	result, errMsg = p.pick("clif.copyPackage")
	if errMsg != "" || result != `"svc.Orders"` {
		t.Errorf("copyPackage from the picker = %s %s, want the cursor's document, svc.Orders", result, errMsg)
	}

	// Zed does nothing with a command's result, so from a picker it is shown.
	if !slices.ContainsFunc(p.sent(protocol.MethodWindowShowMessage), func(m jsontext.Value) bool {
		return strings.Contains(string(m), "svc.Orders")
	}) {
		t.Error("copyPackage from the picker did not show the package")
	}

	// The name under the cursor, not an argument: new models.User() on line 3.
	p.cursor(docURI, 2, 22)

	result, errMsg = p.pick("cfmleditor.showComponentPath")
	if errMsg != "" || !strings.Contains(result, "User.cfc") {
		t.Errorf("showComponentPath from the picker = %s %s, want %s", result, errMsg, userURI)
	}
}

// Only requests that follow the cursor move it. Inlay hints are asked for
// every visible document; a picked command that followed them acted on
// whichever was painted last.
func TestOnlyCursorRequestsMoveTheFocus(t *testing.T) {
	dir := t.TempDir()
	aURI := writeTestFile(t, filepath.Join(dir, "a.cfc"), "component {}\n")
	bURI := writeTestFile(t, filepath.Join(dir, "b.cfc"), "component {}\n")

	p := newPickerSession(t, dir)
	p.open(aURI, "component {}\n")
	p.open(bURI, "component {}\n")
	p.cursor(aURI, 0, 0)

	p.request(protocol.MethodTextDocumentInlayHint, protocol.InlayHintParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: bURI},
		Range:        protocol.Range{End: protocol.Position{Line: 1}},
	})

	if result, _ := p.pick("clif.copyPackage"); result != `"a"` {
		t.Errorf("copyPackage = %s, want a, where the cursor is, not b, which was only painted", result)
	}

	// A closed document is no longer where the cursor is.
	p.notify(protocol.MethodTextDocumentDidClose, protocol.DidCloseTextDocumentParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: aURI},
	})

	if _, errMsg := p.pick("clif.copyPackage"); !strings.Contains(errMsg, "cursor") {
		t.Errorf("after the document closed, the command should say there is no cursor; got %q", errMsg)
	}
}

// Before any request has shown a cursor there is nothing to act on, and the
// command says so rather than guessing.
func TestAPickedCommandWithNoCursorSaysSo(t *testing.T) {
	p := newPickerSession(t, t.TempDir())

	for _, cmd := range []string{"clif.explainCall", "clif.showFileIndex", "clif.exportDeps"} {
		if _, errMsg := p.pick(cmd); !strings.Contains(errMsg, "cursor") {
			t.Errorf("%s with no cursor: %q, want an error naming the cursor", cmd, errMsg)
		}
	}

	// A workspace command needs no cursor and runs as before.
	if _, errMsg := p.pick("clif.showConnections"); errMsg != "" {
		t.Errorf("showConnections needs no document, got %s", errMsg)
	}
}

// goToMatchingTag answers with a position, which a picker drops; run from one
// it moves the cursor with window/showDocument.
func TestAPickedGoToMatchingTagMovesTheCursor(t *testing.T) {
	dir := t.TempDir()
	text := "<cfif x>\n  <cfset y = 1>\n</cfif>\n"
	docURI := writeTestFile(t, filepath.Join(dir, "a.cfm"), text)

	p := newPickerSession(t, dir)
	p.open(docURI, text)
	p.cursor(docURI, 0, 2)

	if _, errMsg := p.pick("clif.goToMatchingTag"); errMsg != "" {
		t.Fatal(errMsg)
	}

	shown := p.sent(protocol.MethodWindowShowDocument)
	if len(shown) != 1 {
		t.Fatalf("want one window/showDocument, got %d", len(shown))
	}

	var params protocol.ShowDocumentParams
	if err := json.Unmarshal(shown[0], &params); err != nil {
		t.Fatal(err)
	}

	if params.URI != docURI || params.Selection == nil || params.Selection.Start.Line != 2 {
		t.Errorf("want the cursor moved to </cfif> on line 3, got %+v", params)
	}
}

// A command sent with arguments keeps them: the cfmleditor extension passes
// its own, and the cursor's document must not replace them.
func TestArgumentsOutrankTheCursor(t *testing.T) {
	dir := t.TempDir()
	aURI := writeTestFile(t, filepath.Join(dir, "a.cfc"), "component {}\n")
	bURI := writeTestFile(t, filepath.Join(dir, "b.cfc"), "component {}\n")

	p := newPickerSession(t, dir)
	p.open(aURI, "component {}\n")
	p.cursor(aURI, 0, 0)

	result, _ := p.request(protocol.MethodWorkspaceExecuteCommand, protocol.ExecuteCommandParams{
		Command: "clif.copyPackage", Arguments: lspAnyArgs(string(bURI)),
	})
	if string(result) != `"b"` {
		t.Errorf("copyPackage with b's URI = %s, want b", result)
	}

	if n := len(p.sent(protocol.MethodWindowShowMessage)); n != 0 {
		t.Errorf("a command run with its own arguments returns its answer and shows nothing new; got %d messages", n)
	}
}
