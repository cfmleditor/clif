package server

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/cfmleditor/clif/internal/conv"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// A command picker sends a command with no arguments. Zed's (1.21 and later)
// lists executeCommandProvider and runs the pick bare, so a command that works
// on a document — explainCall, showFileIndex, exportDeps — had nothing to work
// on there and answered with an error. The server cannot ask the editor which
// document is focused, but the editor has already said: the requests that
// follow the cursor (a code action and a document highlight each time it
// settles, hover, completion, signature help) carry the document and the
// position. editorFocus keeps the latest, and focusArguments turns it into
// the arguments each document command takes.
//
// Only those requests count. Inlay hints, semantic tokens, diagnostics and
// folding ranges are asked for every visible document, not the one with the
// cursor, and didOpen and didChange name a document without a cursor in it
// (an editor restoring a session opens a dozen).

// editorFocus is where the editor's cursor last was, as far as its requests
// show.
type editorFocus struct {
	mu  sync.Mutex
	uri string
	pos protocol.Position
}

// focusMethods are the requests whose position is the cursor's.
var focusMethods = map[string]bool{
	protocol.MethodTextDocumentCodeAction:        true,
	protocol.MethodTextDocumentDocumentHighlight: true,
	protocol.MethodTextDocumentHover:             true,
	protocol.MethodTextDocumentCompletion:        true,
	protocol.MethodTextDocumentSignatureHelp:     true,
	protocol.MethodTextDocumentDefinition:        true,
	protocol.MethodTextDocumentTypeDefinition:    true,
	protocol.MethodTextDocumentImplementation:    true,
	protocol.MethodTextDocumentReferences:        true,
}

// noteFocus records the cursor a request carries, if it is one of
// focusMethods, and forgets a document that is closed.
func (s *Server) noteFocus(method string, params []byte) {
	if method == protocol.MethodTextDocumentDidClose {
		closed := docOf(params)

		s.focus.mu.Lock()
		if closed != "" && closed == s.focus.uri {
			s.focus.uri = ""
		}
		s.focus.mu.Unlock()

		return
	}

	if !focusMethods[method] {
		return
	}

	var p struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
		Position *protocol.Position `json:"position"`
		Range    *protocol.Range    `json:"range"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.TextDocument.URI == "" {
		return
	}

	var pos protocol.Position

	switch {
	case p.Position != nil:
		pos = *p.Position
	case p.Range != nil:
		// A code action's range is the selection; with none it is the cursor.
		pos = p.Range.Start
	default:
		return
	}

	s.focus.mu.Lock()
	s.focus.uri, s.focus.pos = p.TextDocument.URI, pos
	s.focus.mu.Unlock()
}

// focused is the document and position editorFocus holds, and false when the
// editor has shown none.
func (s *Server) focused() (string, protocol.Position, bool) {
	s.focus.mu.Lock()
	defer s.focus.mu.Unlock()

	return s.focus.uri, s.focus.pos, s.focus.uri != ""
}

// errNoFocus answers a document command sent with no arguments before any
// request has shown where the cursor is.
var errNoFocus = errors.New("no CFML document has had the cursor yet: click into one and run the command again")

// focusArguments are the arguments a document command takes, filled in from
// the cursor, for a command sent with none. ok is false for a command that
// needs no document (it runs as sent) or that takes input the cursor does not
// give (a route, a search, a function name: those are reached through code
// actions or the editor's own features).
func (s *Server) focusArguments(command string) (args []protocol.LSPAny, ok bool, err error) {
	switch command {
	case "clif.format", "clif.showFileIndex", "clif.openActiveApplicationFile",
		"clif.copyPackage", "clif.exportDeps", "clif.explainCall",
		"clif.goToMatchingTag", "clif.showComponentPath":
	default:
		return nil, false, nil
	}

	docURI, pos, has := s.focused()
	if !has {
		return nil, false, errNoFocus
	}

	switch command {
	case "clif.explainCall":
		return lspAnyArgs(docURI, pos.Line), true, nil
	case "clif.goToMatchingTag":
		return lspAnyArgs(docURI, pos.Line, pos.Character), true, nil
	case "clif.showComponentPath":
		name := s.componentNameAt(docURI, pos)
		if name == "" {
			return nil, false, errors.New("the cursor is not on a component name")
		}

		return lspAnyArgs(name, docURI), true, nil
	default:
		return lspAnyArgs(docURI), true, nil
	}
}

// componentNameAt is the dotted name under pos (models.User), or the word
// when there is no dot (User).
func (s *Server) componentNameAt(docURI string, pos protocol.Position) string {
	content, ok := s.getDocument(s.documentURI(docURI))
	if !ok {
		return ""
	}

	off := min(lineStartOffset(content, int(pos.Line))+byteCol(content, int(pos.Line), pos.Character), len(content))

	if name := dottedIdentAt(content, off); name != "" {
		return name
	}

	if start, end, ok := wordSpanAt(content, off); ok {
		return content[start:end]
	}

	return ""
}

// showFocusResult shows what a command run from the cursor answered, where
// the command itself only returns it: a client that ran it with arguments of
// its own (the cfmleditor extension) reads the return value, but Zed does
// nothing with it, so from a picker the command appeared to do nothing.
func (s *Server) showFocusResult(ctx context.Context, command, docURI string, result any) {
	switch command {
	case "clif.copyPackage":
		if pkg, ok := result.(string); ok && pkg != "" {
			s.notifyInfo(ctx, "Package: "+pkg)
		}
	case "clif.goToMatchingTag":
		pos, ok := result.(map[string]any)
		if !ok {
			return
		}

		line, lok := pos["line"].(int)
		char, cok := pos["character"].(uint32)

		if !lok || !cok || line < 0 {
			return
		}

		at := protocol.Position{Line: conv.Uint32(line), Character: char}
		takeFocus := true
		s.call(ctx, protocol.MethodWindowShowDocument, &protocol.ShowDocumentParams{
			URI:       uri.URI(docURI),
			TakeFocus: &takeFocus,
			Selection: &protocol.Range{Start: at, End: at},
		})
	}
}
