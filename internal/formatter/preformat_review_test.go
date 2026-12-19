package formatter

import (
	"bytes"
	"testing"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/cfmleditor/clif/internal/language"
)

// A re-parse that gives up leaves the last source that has a tree.
func TestReviewPreformatSurvivesAReparseTimeout(t *testing.T) {
	src := []byte("<div><br></div>\n")

	tree := language.Parse(language.CFML, src, nil)
	defer tree.Close()

	out, got, owned := preformat(src, tree, func([]byte) *sitter.Tree { return nil })
	if owned != nil {
		defer owned.Close()
	}

	if got != tree || !bytes.Equal(out, src) {
		t.Errorf("source %q with tree %v", out, got != nil)
	}
}
