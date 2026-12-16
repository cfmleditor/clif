package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/frameworkapi"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

const stubHandler = `component {
	function index( event, rc, prc ) {
		event.getValue( "x" );
		event.
	}
}`

// stubServer opens a ColdBox handler in a workspace that has no ColdBox, with
// the coldbox preset named, so everything about event comes from the stubs.
func stubServer(t *testing.T) (*Server, uri.URI) {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, "handlers", "Main.cfc")

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(stubHandler), 0o600); err != nil {
		t.Fatal(err)
	}

	s := newTestServer()
	s.stubCacheDir = filepath.Join(t.TempDir(), "stubs")
	s.Frameworks = []string{"coldbox"}
	s.ComponentResolvers = config.FrameworkResolvers(s.Frameworks)

	docURI := uri.File(path)

	open, err := json.Marshal(protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{URI: docURI, LanguageID: "cfml", Version: 1, Text: stubHandler},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.handleDidOpen(context.Background(), open); err != nil {
		t.Fatal(err)
	}

	return s, docURI
}

func stubPos(t *testing.T, line int, needle string, offset int) protocol.Position {
	t.Helper()

	text := strings.Split(stubHandler, "\n")[line]

	col := strings.Index(text, needle)
	if col < 0 {
		t.Fatalf("%q not on line %d", needle, line)
	}

	return protocol.Position{Line: uint32(line), Character: lineCol(text, col+offset)}
}

func stubParams(t *testing.T, docURI uri.URI, pos protocol.Position) []byte {
	t.Helper()

	b, err := json.Marshal(protocol.TextDocumentPositionParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: docURI}, Position: pos,
	})
	if err != nil {
		t.Fatal(err)
	}

	return b
}

// TestStubsAreDocumentedButNeverJumpedTo: with ColdBox not checked out, a
// method on event hovers with ColdBox's own doc comment, completes with it and
// shows it in signature help, and go-to-definition — which found the stub —
// answers nothing rather than send the editor to a file that does not exist.
func TestStubsAreDocumentedButNeverJumpedTo(t *testing.T) {
	s, docURI := stubServer(t)
	ctx := context.Background()
	onGetValue := stubParams(t, docURI, stubPos(t, 2, "getValue", 1))

	hover, err := s.handleHover(ctx, onGetValue)
	if err != nil || hover == nil {
		t.Fatalf("no hover: %v", err)
	}

	h, _ := hover.(*protocol.Hover)
	if h == nil {
		t.Fatalf("hover is %T", hover)
	}

	if v := markupContent(t, h.Contents).Value; !strings.Contains(v, "Get a value from the public or private request collection") ||
		!strings.Contains(v, "`name` — The key name") {
		t.Errorf("hover lacks ColdBox's docs:\n%s", v)
	}

	found, err := s.definitionAnswer(ctx, onGetValue)
	if err != nil {
		t.Fatal(err)
	}

	loc, _ := found.(protocol.Location)
	if !frameworkapi.IsStubURI(string(loc.URI)) {
		t.Fatalf("definition should have reached the stub before being filtered, got %#v", found)
	}

	def, err := s.handleDefinition(ctx, onGetValue)
	if err != nil {
		t.Fatal(err)
	}

	matLoc, ok := def.(protocol.Location)
	if !ok {
		t.Fatalf("definition answered %#v; want materialized stub Location", def)
	}

	matPath := cfpath.FromURI(string(matLoc.URI))
	if !strings.HasPrefix(matPath, s.stubCacheDir+string(filepath.Separator)) {
		t.Fatalf("definition path %q not under stubCacheDir %q", matPath, s.stubCacheDir)
	}

	data, err := os.ReadFile(matPath)
	if err != nil {
		t.Fatalf("materialized stub unreadable: %v", err)
	}

	matLines := strings.Split(string(data), "\n")
	if int(matLoc.Range.Start.Line) >= len(matLines) || !strings.Contains(strings.ToLower(matLines[matLoc.Range.Start.Line]), "getvalue") {
		t.Errorf("materialized stub line %d does not declare getValue: %q", matLoc.Range.Start.Line, matLines[min(int(matLoc.Range.Start.Line), len(matLines)-1)])
	}

	openMat, err := json.Marshal(protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{URI: matLoc.URI, LanguageID: "cfml", Version: 1, Text: string(data)},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.handleDidOpen(ctx, openMat); err != nil {
		t.Fatal(err)
	}

	s.mu.RLock()
	_, matParsed := s.parseResults[matLoc.URI]
	s.mu.RUnlock()

	if matParsed || s.index.HasFile(matLoc.URI) {
		t.Errorf("opening materialized stub %s took it for workspace code", matLoc.URI)
	}

	sig, err := s.handleSignatureHelp(ctx, stubParams(t, docURI, stubPos(t, 2, `"x"`, 0)))
	if err != nil {
		t.Fatal(err)
	}

	help, _ := sig.(*protocol.SignatureHelp)
	if help == nil || len(help.Signatures) == 0 {
		t.Fatalf("no signature help: %#v", sig)
	}

	if doc, _ := help.Signatures[0].Documentation.(*protocol.MarkupContent); doc == nil || !strings.Contains(doc.Value, "Get a value") {
		t.Errorf("signature lacks the doc: %#v", help.Signatures[0].Documentation)
	}

	if len(help.Signatures[0].Parameters) == 0 || help.Signatures[0].Parameters[0].Documentation == nil {
		t.Errorf("the first argument is undocumented: %#v", help.Signatures[0].Parameters)
	}

	req, err := json.Marshal(protocol.CompletionParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
		Position:     stubPos(t, 3, "event.", len("event.")),
	})
	if err != nil {
		t.Fatal(err)
	}

	res, err := s.handleCompletion(ctx, req)
	if err != nil {
		t.Fatal(err)
	}

	list, _ := res.(*protocol.CompletionList)
	if list == nil {
		t.Fatalf("completion is %T", res)
	}

	var item *protocol.CompletionItem

	for i := range list.Items {
		if list.Items[i].Label == "getValue" {
			item = &list.Items[i]
		}
	}

	if item == nil {
		t.Fatalf("getValue not offered after event.: %d items", len(list.Items))
	}

	if doc, _ := item.Documentation.(*protocol.MarkupContent); doc == nil || !strings.Contains(doc.Value, "Get a value") {
		t.Errorf("getValue's item lacks the doc: %#v", item.Documentation)
	}

	symbols, err := s.handleWorkspaceSymbol(ctx, []byte(`{"query":"getValue"}`))
	if err != nil {
		t.Fatal(err)
	}

	list2, ok := symbols.([]protocol.SymbolInformation)
	if !ok {
		t.Fatalf("workspace symbols are %T", symbols)
	}

	for _, sym := range list2 {
		if frameworkapi.IsStubURI(string(sym.Location.URI)) {
			t.Errorf("workspace symbols list the stub's %s", sym.Name)
		}
	}
}

// TestAClientThatFetchesContentIsSentToTheStub: a client that declares
// workspace/textDocumentContent is offered the clif-stub scheme, and
// go-to-definition on a stubbed method answers a clif-stub URI whose text the
// server serves, rather than nothing. A clif-stub document the editor opens is
// not indexed as workspace code.
func TestAClientThatFetchesContentIsSentToTheStub(t *testing.T) {
	s, docURI := stubServer(t)
	ctx := context.Background()

	advertised := func() string {
		b, err := json.Marshal(s.capabilities())
		if err != nil {
			t.Fatal(err)
		}

		return string(b)
	}

	const want = `"textDocumentContent":{"schemes":["` + frameworkapi.ContentScheme + `"]}`

	if c := advertised(); strings.Contains(c, "textDocumentContent") {
		t.Errorf("content scheme advertised to a client that does not fetch it: %s", c)
	}

	s.stubContent = true

	if c := advertised(); !strings.Contains(c, want) {
		t.Fatalf("content scheme not advertised: %s", c)
	}

	def, err := s.handleDefinition(ctx, stubParams(t, docURI, stubPos(t, 2, "getValue", 1)))
	if err != nil {
		t.Fatal(err)
	}

	loc, _ := def.(protocol.Location)
	if !frameworkapi.IsContentURI(string(loc.URI)) {
		t.Fatalf("definition answered %#v; want a %s URI", def, frameworkapi.ContentScheme)
	}

	req, err := json.Marshal(protocol.TextDocumentContentParams{URI: loc.URI})
	if err != nil {
		t.Fatal(err)
	}

	// The editor sends the URI back as the protocol reads it: the same one.
	var back protocol.TextDocumentContentParams
	if err := json.Unmarshal(req, &back); err != nil || back.URI != loc.URI {
		t.Errorf("%s reads back as %s (%v)", loc.URI, back.URI, err)
	}

	res, err := s.handleTextDocumentContent(ctx, req)
	if err != nil {
		t.Fatal(err)
	}

	content, _ := res.(*protocol.TextDocumentContentResult)
	if content == nil {
		t.Fatalf("content is %T", res)
	}

	lines := strings.Split(content.Text, "\n")
	if int(loc.Range.Start.Line) >= len(lines) || !strings.Contains(strings.ToLower(lines[loc.Range.Start.Line]), "getvalue") {
		t.Errorf("the definition's line in the served text does not declare getValue: %q", lines[min(int(loc.Range.Start.Line), len(lines)-1)])
	}

	for _, bad := range []string{
		"clif-stub:///coldbox/../../../etc/passwd",
		"clif-stub:///coldbox/nothing/Here.cfc",
		"file:///coldbox/system/web/context/RequestContext.cfc",
	} {
		req, err := json.Marshal(protocol.TextDocumentContentParams{URI: uri.URI(bad)})
		if err != nil {
			t.Fatal(err)
		}

		if res, err := s.handleTextDocumentContent(ctx, req); err == nil {
			t.Errorf("%s served %#v", bad, res)
		}
	}

	open, err := json.Marshal(protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{URI: loc.URI, LanguageID: "cfml", Version: 1, Text: content.Text},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.handleDidOpen(ctx, open); err != nil {
		t.Fatal(err)
	}

	s.mu.RLock()
	_, parsed := s.parseResults[loc.URI]
	s.mu.RUnlock()

	if parsed || s.index.HasFile(loc.URI) {
		t.Errorf("opening %s took it for workspace code", loc.URI)
	}
}

func TestStubReplacementReadOnly(t *testing.T) {
	cache := t.TempDir()
	path := filepath.Join(frameworkapi.Root, "coldbox", "coldbox", "system", "web", "context", "RequestContext.cfc")

	dst, ok := frameworkapi.MaterializeStub(path, cache)
	if !ok {
		t.Fatal("missing stub")
	}

	if err := os.Chmod(dst, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(dst, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(dst, 0o400); err != nil {
		t.Fatal(err)
	}

	if _, ok := frameworkapi.MaterializeStub(path, cache); !ok {
		t.Fatal("replacement failed")
	}

	info, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}

	if info.Mode().Perm()&0o222 != 0 {
		t.Fatal(info.Mode())
	}
}
