package lspdoc

import (
	"testing"

	"go.lsp.dev/protocol"
)

// A range whose end is before its start replaces what is between them; it left
// that text there twice.
func TestApplyChangesPutsARangeInOrder(t *testing.T) {
	at := func(line, char uint32) protocol.Position { return protocol.Position{Line: line, Character: char} }

	for _, r := range []protocol.Range{
		{Start: at(0, 1), End: at(1, 1)},
		{Start: at(1, 1), End: at(0, 1)},
	} {
		got := ApplyChanges("abc\ndef\n", []protocol.TextDocumentContentChangeEvent{
			&protocol.TextDocumentContentChangePartial{Range: r, Text: "-"},
		})
		if got != "a-ef\n" {
			t.Errorf("%v: %q", r, got)
		}
	}
}
