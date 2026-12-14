package server

import (
	"context"
	"encoding/json/v2"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// applySemanticTokenEdits applies edits to data as an editor does: each edit
// against the array as it was before any of them, so in reverse order.
func applySemanticTokenEdits(data []uint32, edits []protocol.SemanticTokensEdit) []uint32 {
	out := slices.Clone(data)

	for _, e := range slices.Backward(edits) {
		out = slices.Replace(out, int(e.Start), int(e.Start+e.DeleteCount), e.Data...)
	}

	return out
}

// Whatever two token arrays differ by, the edits turn the first into the
// second, start and end on a token's boundary, and are none when the two are
// the same.
func TestSemanticTokenEditsTurnTheOldTokensIntoTheNew(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))

	randomTokens := func(n int) []uint32 {
		out := make([]uint32, n*semTokenWidth)
		for i := range out {
			out[i] = uint32(rng.IntN(3)) // small values, so matches are common
		}

		return out
	}

	for range 2000 {
		old := randomTokens(rng.IntN(8))
		next := slices.Clone(old)

		// Some edits change a span; the rest replace the array outright.
		if rng.IntN(4) > 0 && len(old) > 0 {
			at := rng.IntN(len(old)/semTokenWidth+1) * semTokenWidth
			del := min(rng.IntN(3)*semTokenWidth, len(old)-at)
			next = slices.Replace(next, at, at+del, randomTokens(rng.IntN(3))...)
		} else {
			next = randomTokens(rng.IntN(8))
		}

		edits := semanticTokenEdits(old, next)

		if got := applySemanticTokenEdits(old, edits); !slices.Equal(got, next) {
			t.Fatalf("old %v, next %v: edits %+v give %v", old, next, edits, got)
		}

		if slices.Equal(old, next) && len(edits) != 0 {
			t.Fatalf("equal arrays gave edits %+v", edits)
		}

		for _, e := range edits {
			if e.Start%semTokenWidth != 0 || e.DeleteCount%semTokenWidth != 0 || len(e.Data)%semTokenWidth != 0 {
				t.Fatalf("old %v, next %v: edit %+v does not keep to token boundaries", old, next, e)
			}
		}
	}
}

// An editor that holds the last full answer and asks for the difference gets
// edits that bring it to the tokens of the document as it now stands; a
// previous result id the server does not hold gets the tokens in full.
func TestSemanticTokensDeltaFollowsAnEdit(t *testing.T) {
	s := newTestServer()
	s.Features.SemanticTokens = true

	docURI := uri.URI("file:///workspace/Greeter.cfc")
	set := func(content string) {
		s.setDocument(docURI, content)
		s.mu.Lock()
		s.parseResults[docURI] = parser.Parse(docURI, content)
		s.mu.Unlock()
	}

	lines := []string{
		"component {",
		"\tpublic any function greet(required string userId) {",
		"\t\tvar svc = new models.UserService();",
		"\t\tlocal.out = svc.findUser(userId);",
		"\t\treturn helper(arguments.userId);",
		"\t}",
		"}",
	}
	set(strings.Join(lines, "\n"))

	raw, err := json.Marshal(protocol.SemanticTokensParams{TextDocument: protocol.TextDocumentIdentifier{URI: docURI}})
	if err != nil {
		t.Fatal(err)
	}

	fullAny, err := s.handleSemanticTokensFull(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}

	full, ok := fullAny.(*protocol.SemanticTokens)
	if !ok || full.ResultID == nil || len(full.Data) == 0 {
		t.Fatalf("full answer %#v, want tokens with a result id", fullAny)
	}

	// A line inserted in the middle: the tokens before it stay, the next
	// token's line delta moves.
	edited := slices.Insert(slices.Clone(lines), 3, "\t\tvar extra = trim(userId);")
	set(strings.Join(edited, "\n"))

	delta := func(previous string) any {
		t.Helper()

		raw, err := json.Marshal(protocol.SemanticTokensDeltaParams{
			TextDocument:     protocol.TextDocumentIdentifier{URI: docURI},
			PreviousResultID: previous,
		})
		if err != nil {
			t.Fatal(err)
		}

		res, err := s.handleSemanticTokensFullDelta(context.Background(), raw)
		if err != nil {
			t.Fatal(err)
		}

		return res
	}

	want := computeSemanticTokens(strings.Join(edited, "\n"), "/workspace/Greeter.cfc", s.parseResults[docURI], nil)

	d, ok := delta(*full.ResultID).(*protocol.SemanticTokensDelta)
	if !ok || d.ResultID == nil || *d.ResultID == *full.ResultID {
		t.Fatalf("delta answer %#v, want edits under a new result id", d)
	}

	if got := applySemanticTokenEdits(full.Data, d.Edits); !slices.Equal(got, want) {
		t.Fatalf("the edits give %v, want %v", got, want)
	}

	if n := len(d.Edits[0].Data); n >= len(want) {
		t.Errorf("the edit resends %d of %d integers: not a delta", n, len(want))
	}

	// Unchanged since: no edits.
	same, ok := delta(*d.ResultID).(*protocol.SemanticTokensDelta)
	if !ok || len(same.Edits) != 0 {
		t.Errorf("an unchanged document gave %#v, want no edits", same)
	}

	// A result the server no longer holds: the tokens in full.
	if stale, ok := delta(*full.ResultID).(*protocol.SemanticTokens); !ok || !slices.Equal(stale.Data, want) || stale.ResultID == nil {
		t.Errorf("a stale result id gave %#v, want the full tokens with a result id", stale)
	}

	// Closing the document lets go of the tokens kept for it.
	closeRaw, err := json.Marshal(protocol.DidCloseTextDocumentParams{TextDocument: protocol.TextDocumentIdentifier{URI: docURI}})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.handleDidClose(context.Background(), closeRaw); err != nil {
		t.Fatal(err)
	}

	s.mu.RLock()
	_, kept := s.semTokenResults[docURI]
	s.mu.RUnlock()

	if kept {
		t.Error("the tokens of a closed document are still kept")
	}
}

// A line typed inside a function is an edit the parse takes in place, moving
// its Content and leaving the regions it split before: the tokens are the new
// text's all the same. They were the old text's, so a delta against them was
// empty and the editor coloured the new line as whatever stood there before.
func TestSemanticTokensFollowAnEditInsideAFunction(t *testing.T) {
	s := newTestServer()
	s.Features.SemanticTokens = true

	docURI := uri.URI("file:///workspace/Greeter.cfc")
	openDoc(t, s, docURI, strings.Join([]string{
		"component {",
		"\tpublic any function greet(required string userId) {",
		"\t\tvar svc = new models.UserService();",
		"\t\treturn helper(arguments.userId);",
		"\t}",
		"}",
	}, "\n"))

	insert := []protocol.TextDocumentContentChangeEvent{partial(3, 3, "\t\tvar extra = trim(userId);\n")}
	if err := callDidChange(t, s, docURI, insert); err != nil {
		t.Fatal(err)
	}

	content, _ := s.getDocument(docURI)
	if !strings.Contains(content, "var extra") {
		t.Fatalf("the edit did not land: %q", content)
	}

	raw, err := json.Marshal(protocol.SemanticTokensParams{TextDocument: protocol.TextDocumentIdentifier{URI: docURI}})
	if err != nil {
		t.Fatal(err)
	}

	res, err := s.handleSemanticTokensFull(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}

	got, ok := res.(*protocol.SemanticTokens)
	if !ok {
		t.Fatalf("answer %#v, want tokens", res)
	}

	if want := computeSemanticTokens(content, "/workspace/Greeter.cfc", parser.Parse(docURI, content), nil); !slices.Equal(got.Data, want) {
		t.Fatalf("tokens after the edit %v, want the new text's %v", got.Data, want)
	}
}
