package formatter

import (
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/language"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

func TestQueryNodeHasTagDoesNotPoisonSharedStartByte(t *testing.T) {
	querySrc := []byte(`SELECT * FROM t WHERE ((a = 1) AND b = <cfqueryparam value="#x#">)`)

	tree := language.Parse(language.CFQuery, querySrc, nil)
	defer tree.Close()

	f := New(&Options{})
	f.src = querySrc

	// Find two distinct nodes sharing StartByte where the outer contains a CF
	// tag and the inner does not.
	var outer, inner *sitter.Node

	var walk func(n *sitter.Node)

	walk = func(n *sitter.Node) {
		if n == nil {
			return
		}

		if n.Kind() == "paren_expr" {
			if outer == nil {
				outer = n
			} else if inner == nil && n.StartByte() == outer.StartByte()+1 {
				inner = n
			}
		}

		for i := range n.ChildCount() {
			walk(n.Child(i))
		}
	}
	walk(tree.RootNode())

	// Also verify direct parent/first-child shared StartByte (e.g. root vs first child
	// or outer binary/paren vs its first child sharing the exact same StartByte).
	root := tree.RootNode()
	if !f.queryNodeHasTag(root) {
		t.Fatalf("expected root query node to contain a CF tag")
	}

	firstChild := root.Child(0)
	if firstChild == nil {
		t.Fatalf("expected non-empty query AST")
	}

	if firstChild.StartByte() == root.StartByte() && f.queryNodeHasTag(firstChild) {
		t.Fatalf("firstChild (%s, %q) falsely poisoned by root's StartByte cache",
			firstChild.Kind(), string(querySrc[firstChild.StartByte():firstChild.EndByte()]))
	}

	// End-to-end format check: `(a = 1)` must stay inline even though the enclosing
	// paren contains `<cfqueryparam>`.
	cfmlSrc := []byte("<cfquery name=\"q\">\n" + string(querySrc) + "\n</cfquery>\n")

	cfmlTree := language.Parse(language.CFML, cfmlSrc, nil)
	defer cfmlTree.Close()

	opts := DefaultOptions()
	opts.ParseQuery = func(b []byte) *sitter.Tree {
		return language.Parse(language.CFQuery, b, nil)
	}

	out, err := Format(cfmlSrc, cfmlTree, &opts)
	if err != nil {
		t.Fatalf("Format failed: %v", err)
	}

	if !strings.Contains(string(out), "(a = 1)") {
		t.Fatalf("expected inline (a = 1) in formatted query, got:\n%s", string(out))
	}
}

func TestSlashSlashOffsetsFindsOverlappingTripleSlash(t *testing.T) {
	src := []byte("a///comment\n")

	f := New(&Options{})
	f.src = src

	offs := f.slashSlashOffsets()
	if len(offs) != 2 || offs[0] != 1 || offs[1] != 2 {
		t.Fatalf("slashSlashOffsets(%q) = %v, want [1 2]", string(src), offs)
	}
}
