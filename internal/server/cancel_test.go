package server

import (
	"bufio"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cflog "github.com/cfmleditor/clif/internal/log"
	"github.com/cfmleditor/clif/internal/vfs"
	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// slowFS reads each file under dir slowly, so a workspace search over it is
// still running when the editor cancels it, and counts the reads.
type slowFS struct {
	vfs.OS

	dir   string
	delay time.Duration
	reads atomic.Int64
}

func (f *slowFS) ReadFile(path string) ([]byte, error) {
	if strings.HasPrefix(path, f.dir) {
		f.reads.Add(1)
		time.Sleep(f.delay)
	}

	return f.OS.ReadFile(path)
}

func (f *slowFS) ReadFileString(path string) (string, error) {
	if strings.HasPrefix(path, f.dir) {
		f.reads.Add(1)
		time.Sleep(f.delay)
	}

	return f.OS.ReadFileString(path)
}

// cancelServer serves a workspace of files that call Lib's doThing() over a
// real connection, and answers the raw stream the editor's side writes to.
func cancelServer(t *testing.T, files int) (*rawPeer, *slowFS, uri.URI) {
	t.Helper()

	dir := t.TempDir()

	for i := range files {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("page%03d.cfm", i)), []byte("<cfscript>\nlib = new Lib();\nlib.doThing();\n</cfscript>\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	fsys := &slowFS{dir: dir, delay: 10 * time.Millisecond}

	lib := "component {\n\tfunction doThing() {}\n}\n"
	if err := os.WriteFile(filepath.Join(dir, "Lib.cfc"), []byte(lib), 0o600); err != nil {
		t.Fatal(err)
	}

	docURI := uri.File(filepath.Join(dir, "Lib.cfc"))

	peer := servePipe(t, func(s *Server) {
		s.FS = fsys
		s.References = true
		s.WorkspaceFolders = []string{dir}
		s.setDocument(docURI, lib)
	})

	return peer, fsys, docURI
}

// servePipe serves a new server, set up by setup, over an in-memory
// connection, and answers the editor's end of it.
func servePipe(t *testing.T, setup func(*Server)) *rawPeer {
	t.Helper()

	a, b := net.Pipe()

	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })

	srvConn := jsonrpc2.NewConn(jsonrpc2.NewStream(a))
	s := NewServer(srvConn, cflog.NewLogger(false))
	setup(s)

	srvConn.Go(context.Background(), s.Handler())

	// A server that stops reading fails the test rather than hanging it: the
	// pipe has no buffer, so a write it does not read blocks.
	if err := b.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}

	peer := &rawPeer{conn: b, frames: make(chan []byte, 1024)}

	go peer.receive()

	return peer
}

// rawPeer is the editor's end of the connection, written and read as frames.
//
// It receives all the while, as an editor does: the pipe has no buffer, so a
// test that wrote while the server did, neither reading, waited on it for good.
type rawPeer struct {
	conn   net.Conn
	frames chan []byte
	err    error // why frames was closed
}

// receive takes in the server's frames until the connection ends.
func (p *rawPeer) receive() {
	defer close(p.frames)

	for r := bufio.NewReader(p.conn); ; {
		frame, err := receiveFrame(r)
		if err != nil {
			p.err = err

			return
		}

		p.frames <- frame
	}
}

// readFrame is the next frame received.
func (p *rawPeer) readFrame() ([]byte, error) {
	if frame, ok := <-p.frames; ok {
		return frame, nil
	}

	return nil, p.err
}

func receiveFrame(r *bufio.Reader) ([]byte, error) {
	length := -1

	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}

		line = strings.TrimSpace(line)
		if line == "" {
			break
		}

		if v, ok := strings.CutPrefix(strings.ToLower(line), "content-length:"); ok {
			if length, err = strconv.Atoi(strings.TrimSpace(v)); err != nil {
				return nil, err
			}
		}
	}

	body := make([]byte, length)
	_, err := io.ReadFull(r, body)

	return body, err
}

// responseTo reads the stream until the response to id, skipping what the
// server sends on its own.
func responseTo(t *testing.T, peer *rawPeer, id int) map[string]jsontext.Value {
	t.Helper()

	for {
		frame, err := peer.readFrame()
		if err != nil {
			t.Fatalf("reading the response to %d: %v", id, err)
		}

		var msg map[string]jsontext.Value
		if err := json.Unmarshal(frame, &msg); err != nil {
			t.Fatal(err)
		}

		if _, isRequest := msg["method"]; isRequest {
			continue
		}

		if string(msg["id"]) == strconv.Itoa(id) {
			return msg
		}
	}
}

func writeFrame(t *testing.T, peer *rawPeer, v any) {
	t.Helper()

	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := fmt.Fprintf(peer.conn, "Content-Length: %d\r\n\r\n%s", len(b), b); err != nil {
		t.Fatal(err)
	}
}

func referencesRequest(id int, docURI uri.URI) map[string]any {
	return map[string]any{
		"jsonrpc": "2.0", "id": id, "method": protocol.MethodTextDocumentReferences,
		"params": protocol.ReferenceParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
				Position:     protocol.Position{Line: 1, Character: 12},
			},
		},
	}
}

// A references search the editor cancels stops reading the workspace and is
// answered RequestCancelled; one it does not cancel finds every call.
func TestACancelledReferencesSearchStops(t *testing.T) {
	const files = 100

	stream, fsys, docURI := cancelServer(t, files)

	writeFrame(t, stream, referencesRequest(1, docURI))

	full := responseTo(t, stream, 1)
	if _, failed := full["error"]; failed {
		t.Fatalf("an uncancelled search failed: %s", full["error"])
	}

	var locs []protocol.Location
	if err := json.Unmarshal(full["result"], &locs); err != nil || len(locs) != files {
		t.Fatalf("an uncancelled search found %d calls (%v), want %d", len(locs), err, files)
	}

	fsys.reads.Store(0)

	writeFrame(t, stream, referencesRequest(2, docURI))
	time.Sleep(30 * time.Millisecond)
	writeFrame(t, stream, map[string]any{"jsonrpc": "2.0", "method": protocol.MethodCancelRequest, "params": map[string]any{"id": 2}})

	cancelled := responseTo(t, stream, 2)

	var rpcErr struct {
		Code int `json:"code"`
	}

	if err := json.Unmarshal(cancelled["error"], &rpcErr); err != nil || rpcErr.Code != int(protocol.CodeRequestCancelled) {
		t.Fatalf("a cancelled search answered %s / %s, want error %d", cancelled["result"], cancelled["error"], protocol.CodeRequestCancelled)
	}

	if n := fsys.reads.Load(); n >= files {
		t.Errorf("the cancelled search went on to read all %d files", n)
	}
}
