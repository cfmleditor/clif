package formatter

import (
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/language"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

func TestFormatDeepUnclosedVoidTagsFlattenedByPreformat(t *testing.T) {
	src := []byte(strings.Repeat("<br>\n", 1005))

	tree := language.Parse(language.CFML, src, nil)
	defer tree.Close()

	opts := DefaultOptions()
	opts.SelfCloseTags = true
	opts.ParseCFML = func(b []byte) *sitter.Tree {
		return language.Parse(language.CFML, b, nil)
	}

	out, err := Format(src, tree, &opts)
	if err != nil {
		t.Fatalf("Format failed on deep unclosed <br> tags: %v", err)
	}

	if !strings.Contains(string(out), "<br />") {
		t.Fatalf("expected self-closed <br /> in formatted output")
	}
}

func TestFindFirstErrorIterativeDeepTree(t *testing.T) {
	src := []byte(strings.Repeat("<div>", 1200) + "<cfset x = >")

	tree := language.Parse(language.CFML, src, nil)
	defer tree.Close()

	errNode := findFirstError(tree.RootNode())
	if errNode == nil {
		t.Fatalf("expected an ERROR/MISSING node on malformed deep input")
	}
}
