package index

import (
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/uri"
)

func TestShapeGenerationUpdatesOnIndexFileFromResultAndIndexEntity(t *testing.T) {
	t.Parallel()

	idx := New()
	childURI := uri.URI("file:///app/Child.cfc")
	pr := parser.Parse(childURI, "component extends=\"Base\" {\n\tfunction run() {}\n}\n")

	idx.IndexParsedFile(childURI, ParsedFile{PR: pr})

	gen1 := idx.ShapeGeneration()

	ext1 := idx.ExtendersByName()
	if len(ext1["base"]) != 1 {
		t.Fatalf("expected Child to extend Base initially, got %+v", ext1)
	}

	// Re-indexing via IndexFileFromResult drops extends; ShapeGeneration and ExtendersByName must advance.
	idx.IndexFileFromResult(childURI, pr.Funcs, pr.ComponentRefs)

	gen2 := idx.ShapeGeneration()
	if gen2 == gen1 {
		t.Fatalf("expected ShapeGeneration to advance after IndexFileFromResult (still %d)", gen2)
	}

	if ext2 := idx.ExtendersByName(); len(ext2["base"]) != 0 {
		t.Fatalf("expected ExtendersByName cache to refresh after IndexFileFromResult, got %+v", ext2)
	}

	// IndexEntity / RefreshEntity must advance ShapeGeneration when an entity name
	// is mentioned by another component's extends clause.
	subURI := uri.URI("file:///app/SubAuthor.cfc")
	subPR := parser.Parse(subURI, "component extends=\"cbAuthor\" {\n}\n")
	idx.IndexParsedFile(subURI, ParsedFile{PR: subPR})

	entityURI := uri.URI("file:///app/Author.cfc")
	plainPR := parser.Parse(entityURI, "component {\n}\n")
	idx.IndexParsedFile(entityURI, ParsedFile{PR: plainPR})

	epr := parser.Parse(entityURI, "component persistent=\"true\" entityname=\"cbAuthor\" {\n}\n")
	genBeforeEntity := idx.ShapeGeneration()
	idx.IndexEntity(entityURI, epr)

	if idx.ShapeGeneration() == genBeforeEntity {
		t.Fatalf("expected ShapeGeneration to advance after IndexEntity")
	}
}

func TestRemoveFilesUnderClearsWriters(t *testing.T) {
	t.Parallel()

	idx := New()
	u := uri.URI("file:///app/sub/A.cfc")
	pr := parser.Parse(u, "component {\n\tfunction f() {}\n}\n")

	idx.IndexParsedFile(u, ParsedFile{PR: pr, Writer: 42})
	idx.RemoveFilesUnder("file:///app/sub")

	idx.mu.RLock()
	_, exists := idx.writers[uriKey(u)]
	idx.mu.RUnlock()

	if exists {
		t.Fatalf("expected RemoveFilesUnder to clear idx.writers entry for %s", u)
	}
}
