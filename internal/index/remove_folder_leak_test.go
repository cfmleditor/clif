package index

import (
	"testing"

	"go.lsp.dev/uri"
)

func TestRemoveFilesUnderClearsHierarchyMetadata(t *testing.T) {
	idx := New()
	u := uri.File("/ws/sub/Child.cfc")

	idx.IndexFile(u, `component extends="app.Base" implements="app.IFoo" {
		property name="svc" delegates="app.Svc";
		function run() { return 1; }
	}`)

	if ext, ok := idx.ExtendsForFile(u); !ok || ext != "app.Base" {
		t.Fatalf("expected ExtendsForFile = app.Base, got %q (%v)", ext, ok)
	}

	idx.RemoveFilesUnder(string(uri.File("/ws/sub")))

	if ext, ok := idx.ExtendsForFile(u); ok || ext != "" {
		t.Fatalf("ExtendsForFile still returned %q (%v) after RemoveFilesUnder", ext, ok)
	}

	if impls := idx.ImplementsForFile(u); len(impls) != 0 {
		t.Fatalf("ImplementsForFile still returned %v after RemoveFilesUnder", impls)
	}

	if dels, ok := idx.DelegatesForFile(u); ok || len(dels) != 0 {
		t.Fatalf("DelegatesForFile still returned %v (%v) after RemoveFilesUnder", dels, ok)
	}

	if len(idx.extends) != 0 || len(idx.implements) != 0 || len(idx.delegates) != 0 {
		t.Fatalf("leaked hierarchy maps after RemoveFilesUnder: extends=%d implements=%d delegates=%d",
			len(idx.extends), len(idx.implements), len(idx.delegates))
	}
}
