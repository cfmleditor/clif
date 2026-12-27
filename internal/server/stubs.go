package server

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/frameworkapi"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// A framework's bundled API stands in for its source when the source is not
// in the workspace (internal/frameworkapi): calls on it resolve, completion
// lists it and hover documents it. Its files exist nowhere an editor can
// open, so no answer that sends the editor to a location may name one by its
// path: an editor that asks the server for a document's text is given its
// clif-stub URI instead, and any other is not sent there at all.

// stubLocations is a definition-style answer (a Location, a *Location, or a
// list of either) as the editor can follow it: a stub location named by its
// clif-stub URI for an editor that asks the server for a document's text
// (handleTextDocumentContent), or a materialized read-only file in the stub
// cache directory for editors without workspace/textDocumentContent (e.g. Zed).
func (s *Server) stubLocations(v any) any {
	if s.stubContent {
		return editStubLocations(v, stubContentURI)
	}

	return editStubLocations(v, s.materializeStubURI)
}

func (s *Server) stubCacheRoot() string {
	if s.stubCacheDir != "" {
		return s.stubCacheDir
	}

	return frameworkapi.DefaultStubCacheDir()
}

func (s *Server) materializeStubURI(u uri.URI) (uri.URI, bool) {
	dst, ok := frameworkapi.MaterializeStub(cfpath.FromURI(string(u)), s.stubCacheRoot())
	if !ok {
		return "", false
	}

	return uri.File(dst), true
}

func (s *Server) isMaterializedStubURI(u uri.URI) bool {
	p := cfpath.FromURI(string(u))
	if p == "" {
		return false
	}

	root := filepath.Clean(s.stubCacheRoot()) + string(filepath.Separator)

	return strings.HasPrefix(filepath.Clean(p), root)
}

// shownURI is u as an editor can open it: a stub's as stubLocations names it,
// any other as it is.
func (s *Server) shownURI(u uri.URI) uri.URI {
	if !frameworkapi.IsStubURI(string(u)) {
		return u
	}

	rewrite := s.materializeStubURI
	if s.stubContent {
		rewrite = stubContentURI
	}

	if shown, ok := rewrite(u); ok {
		return shown
	}

	return u
}

// shownFile is the file a URI shownURI gave stands for, as a hierarchy's item
// comes back from the editor with it.
func (s *Server) shownFile(u uri.URI) string {
	if p, ok := frameworkapi.ContentPath(string(u)); ok {
		return p
	}

	file := cfpath.FromURI(string(u))

	if s.isMaterializedStubURI(u) {
		if rel, ok := cfpath.Under(file, s.stubCacheRoot()); ok {
			return filepath.Join(frameworkapi.Root, filepath.FromSlash(rel))
		}
	}

	return file
}

// stubContentURI is the clif-stub URI of a stub's file URI.
func stubContentURI(u uri.URI) (uri.URI, bool) {
	c, ok := frameworkapi.ContentURI(cfpath.FromURI(string(u)))

	return uri.URI(c), ok
}

// editStubLocations passes each stub location of a definition-style answer to
// rewrite, keeping it under the URI rewrite gives and dropping it when rewrite
// gives none; any other location stays as it is.
func editStubLocations(v any, rewrite func(uri.URI) (uri.URI, bool)) any {
	switch l := v.(type) {
	case protocol.Location:
		if frameworkapi.IsStubURI(string(l.URI)) {
			u, ok := rewrite(l.URI)
			if !ok {
				return nil
			}

			l.URI = u
		}

		return l
	case *protocol.Location:
		if l != nil && frameworkapi.IsStubURI(string(l.URI)) {
			u, ok := rewrite(l.URI)
			if !ok {
				return nil
			}

			out := *l
			out.URI = u

			return &out
		}
	case []protocol.Location:
		kept := make([]protocol.Location, 0, len(l))

		for i := range l {
			loc := l[i]

			if frameworkapi.IsStubURI(string(loc.URI)) {
				u, ok := rewrite(loc.URI)
				if !ok {
					continue
				}

				loc.URI = u
			}

			kept = append(kept, loc)
		}

		switch len(kept) {
		case 0:
			return nil
		case 1:
			return kept[0]
		default:
			return kept
		}
	case []protocol.LocationLink:
		kept := make([]protocol.LocationLink, 0, len(l))

		for i := range l {
			link := l[i]

			if frameworkapi.IsStubURI(string(link.TargetURI)) {
				u, ok := rewrite(link.TargetURI)
				if !ok {
					continue
				}

				link.TargetURI = u
			}

			kept = append(kept, link)
		}

		if len(kept) == 0 {
			return nil
		}

		return kept
	}

	return v
}

// handleTextDocumentContent answers workspace/textDocumentContent with the
// text of the stub a clif-stub URI names: what go-to-definition into a
// framework the workspace does not hold opens, read-only.
func (s *Server) handleTextDocumentContent(_ context.Context, rawParams []byte) (any, error) {
	var params protocol.TextDocumentContentParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, err
	}

	p, ok := frameworkapi.ContentPath(string(params.URI))
	if !ok {
		return nil, fmt.Errorf("no document %s", params.URI)
	}

	text, _ := frameworkapi.StubText(p)

	return &protocol.TextDocumentContentResult{Text: text}, nil
}

// clientFetchesContent reports whether the client asks the server for a
// document's text by URI (workspace/textDocumentContent).
func clientFetchesContent(caps protocol.ClientCapabilities) bool {
	return caps.Workspace != nil && caps.Workspace.TextDocumentContent != nil
}

// stubDoc is the documentation of a function the bundled API declares, or
// nil for any other.
func stubDoc(def *parser.FunctionDef) *frameworkapi.Doc {
	if def == nil || !frameworkapi.IsStubURI(string(def.URI)) {
		return nil
	}

	d, ok := frameworkapi.DocAt(cfpath.FromURI(string(def.URI)), def.Line)
	if !ok {
		return nil
	}

	return d
}

// stubDocMarkup is stubDoc as completion documentation.
func stubDocMarkup(def *parser.FunctionDef) *protocol.MarkupContent {
	d := stubDoc(def)
	if d == nil {
		return nil
	}

	return &protocol.MarkupContent{Kind: protocol.MarkupKindMarkdown, Value: d.Markdown()}
}
