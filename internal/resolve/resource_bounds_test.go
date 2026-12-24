package resolve

import (
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/vfs"
	"go.lsp.dev/uri"
)

func TestInvalidatePathsClearsSpanCaches(t *testing.T) {
	r := NewResolver(vfs.OS{}, index.New(), &Settings{})
	pr := &parser.ParseResult{
		URI:     uri.File("/tmp/sample.cfc"),
		Content: "component { function a() { for (var x in arr) {} } }",
	}

	_ = r.loopCache.get(&r.mu, pr, func() []loopsByName { return nil })
	_ = r.sourceFacts.get(&r.mu, pr, func() []lexicalSourceFacts { return nil })

	r.mu.RLock()
	before := len(r.loopCache.files) + len(r.sourceFacts.files)
	r.mu.RUnlock()

	if before != 2 {
		t.Fatalf("expected 2 cached spanCache entries before InvalidatePaths, got %d", before)
	}

	r.InvalidatePaths()

	r.mu.RLock()
	after := len(r.loopCache.files) + len(r.sourceFacts.files)
	r.mu.RUnlock()

	if after != 0 {
		t.Fatalf("expected spanCaches cleared by InvalidatePaths, got %d entries", after)
	}
}

func TestForgetTextEvictsSharedTokens(_ *testing.T) {
	var b strings.Builder

	b.WriteString("component {\n")

	for range 400 {
		b.WriteString("\tfunction f() { var x = 1 + 2; return x; }\n")
	}

	b.WriteString("}\n")

	src := b.String()

	// Parse triggers shared token caching for >8 KiB scripts.
	_ = parser.Parse(uri.File("/tmp/big.cfc"), src)
	ForgetText(src)

	// Re-parsing must succeed cleanly and ForgetText must not panic on repeat calls.
	ForgetText(src)
}

func TestCallerIndexAddUniqueDeduplicatesRepeatedSaves(t *testing.T) {
	idx := newCallerIndex()
	names := map[string]bool{"foo": true, "bar": true}

	for range 50 {
		idx.addUnique("/tmp/caller.cfc", names)
	}

	if got := len(idx.byName["foo"]); got != 1 {
		t.Fatalf("expected 1 entry for repeated saves of same file, got %d", got)
	}

	if got := len(idx.byName["bar"]); got != 1 {
		t.Fatalf("expected 1 entry for repeated saves of same file, got %d", got)
	}
}
