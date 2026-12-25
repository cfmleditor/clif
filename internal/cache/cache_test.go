package cache

import (
	"testing"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

const testURI = uri.URI("file:///test.cfc")

func TestGetFunc_Hit(t *testing.T) {
	c := New()
	c.PutFunc(testURI, "init", []protocol.CompletionItem{{Label: "x"}})

	got := c.GetFunc(testURI, "init")
	if len(got) != 1 || got[0].Label != "x" {
		t.Errorf("expected hit, got %v", got)
	}
}

func TestGetFile_Hit(t *testing.T) {
	c := New()
	c.PutFile(testURI, []protocol.CompletionItem{{Label: "y"}})

	got := c.GetFile(testURI)
	if len(got) != 1 || got[0].Label != "y" {
		t.Errorf("expected hit, got %v", got)
	}
}

func TestInvalidate(t *testing.T) {
	c := New()
	c.PutFunc(testURI, "init", []protocol.CompletionItem{{Label: "a"}})
	c.PutFile(testURI, []protocol.CompletionItem{{Label: "b"}})
	c.Invalidate(testURI)

	if c.GetFunc(testURI, "init") != nil || c.GetFile(testURI) != nil {
		t.Error("expected all cleared")
	}
}

func TestFuncCacheIndependent(t *testing.T) {
	c := New()
	c.PutFunc(testURI, "init", []protocol.CompletionItem{{Label: "a"}})
	c.PutFunc(testURI, "save", []protocol.CompletionItem{{Label: "b"}})
	// Overwrite init with new items
	c.PutFunc(testURI, "init", []protocol.CompletionItem{{Label: "c"}})
	// save unchanged
	if got := c.GetFunc(testURI, "save"); len(got) != 1 || got[0].Label != "b" {
		t.Errorf("save should be unchanged, got %v", got)
	}

	if got := c.GetFunc(testURI, "init"); len(got) != 1 || got[0].Label != "c" {
		t.Errorf("init should be updated, got %v", got)
	}
}
