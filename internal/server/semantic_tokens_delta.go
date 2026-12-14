package server

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/cfmleditor/clif/internal/conv"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// semTokenResult is a document's semantic tokens as last sent in full, and the
// result id they were sent under.
type semTokenResult struct {
	id   string
	data []uint32
}

// semTokenWidth is the number of integers one token takes in the encoding:
// line delta, start delta, length, type, modifiers.
const semTokenWidth = 5

// rememberSemanticTokens gives tokens, a full answer for docURI, a fresh result
// id and keeps them, so a later delta request can be answered with only what
// changed.
func (s *Server) rememberSemanticTokens(docURI uri.URI, tokens *protocol.SemanticTokens) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.semTokenSeq++
	id := strconv.FormatUint(s.semTokenSeq, 10)
	tokens.ResultID = &id

	if s.semTokenResults == nil {
		s.semTokenResults = map[uri.URI]semTokenResult{}
	}

	s.semTokenResults[docURI] = semTokenResult{id: id, data: tokens.Data}
}

// handleSemanticTokensFullDelta answers textDocument/semanticTokens/full/delta:
// the edits that turn the tokens last sent under previousResultId into the
// document's tokens now. When that result is not the one kept (an older one,
// or none since the document was opened or the server restarted), it answers
// with the tokens in full, as the protocol allows; either way the new tokens
// are kept under a new id.
//
// Tokens are delta-encoded, each relative to the one before, so an edit on one
// line changes the tokens on it and at most the line delta of the next: the
// rest of the array is unchanged, and one edit covering the span between the
// common prefix and the common suffix is the whole difference.
func (s *Server) handleSemanticTokensFullDelta(_ context.Context, rawParams []byte) (any, error) {
	if !s.Features.SemanticTokens {
		return nil, nil
	}

	var params protocol.SemanticTokensDeltaParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, err
	}

	docURI := params.TextDocument.URI

	tokens, err := s.semanticTokensForDocument(docURI, nil)
	if tokens == nil || err != nil {
		return tokens, err
	}

	s.mu.RLock()
	prev, ok := s.semTokenResults[docURI]
	s.mu.RUnlock()

	s.rememberSemanticTokens(docURI, tokens)

	if !ok || prev.id != params.PreviousResultID {
		return tokens, nil
	}

	return &protocol.SemanticTokensDelta{
		ResultID: tokens.ResultID,
		Edits:    semanticTokenEdits(prev.data, tokens.Data),
	}, nil
}

// semanticTokenEdits is the edits that turn old into next: none when they are
// equal, else one replacing what lies between their common prefix and common
// suffix. Both are measured in whole tokens, so an edit never starts or ends
// inside one, and the suffix never reaches into the prefix.
func semanticTokenEdits(old, next []uint32) []protocol.SemanticTokensEdit {
	prefix := 0
	for prefix < len(old) && prefix < len(next) && old[prefix] == next[prefix] {
		prefix++
	}

	prefix -= prefix % semTokenWidth

	if prefix == len(old) && prefix == len(next) {
		return []protocol.SemanticTokensEdit{}
	}

	suffix := 0
	for suffix < len(old)-prefix && suffix < len(next)-prefix &&
		old[len(old)-1-suffix] == next[len(next)-1-suffix] {
		suffix++
	}

	suffix -= suffix % semTokenWidth

	data := next[prefix : len(next)-suffix]

	return []protocol.SemanticTokensEdit{{
		Start:       conv.Uint32(prefix),
		DeleteCount: conv.Uint32(len(old) - suffix - prefix),
		Data:        append([]uint32(nil), data...),
	}}
}
