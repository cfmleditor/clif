package formatter

import (
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

type preformatEdit struct {
	start, end  uint
	replacement string
}

// preformat rewrites the source to convert void elements into self-closing
// tags (e.g. <br> → <br />), then re-parses.
// Body content after the start_tag is moved outside the self-closing tag.
// The returned owned tree, when non-nil, is the caller's to Close; the tree
// passed in stays the caller's own either way.
func preformat(src []byte, tree *sitter.Tree, parse func([]byte) *sitter.Tree) (outSrc []byte, outTree *sitter.Tree, owned *sitter.Tree) {
	// Converting an element replaces it whole, so collectEdits cannot descend
	// into its body on the same pass and any void element nested there is left
	// alone. Repeat until the source stops changing — otherwise the first
	// format leaves conversions that a second format performs, and an
	// unchanged file keeps producing a new diff on every save.
	const maxPasses = 10

	for range maxPasses {
		var edits []preformatEdit

		collectEdits(tree.RootNode(), src, &edits)

		if len(edits) == 0 {
			break
		}

		next := applyPreformatEdits(src, edits)

		// A parse that gives up (language.MaxParseTime) leaves the source
		// that was last read.
		parsed := parse(next)
		if parsed == nil {
			break
		}

		if owned != nil {
			owned.Close()
		}

		src, owned, tree = next, parsed, parsed
	}

	return src, tree, owned
}

func applyPreformatEdits(src []byte, edits []preformatEdit) []byte {
	total := len(src)
	for _, e := range edits {
		total += len(e.replacement) - int(e.end-e.start)
	}

	out := make([]byte, 0, max(total, 0))
	cursor := uint(0)

	for _, e := range edits {
		if e.start < cursor || e.end > uint(len(src)) || e.start > e.end {
			continue
		}

		out = append(out, src[cursor:e.start]...)
		out = append(out, e.replacement...)
		cursor = e.end
	}

	out = append(out, src[cursor:]...)

	return out
}

func collectEdits(root *sitter.Node, src []byte, edits *[]preformatEdit) {
	if root == nil {
		return
	}

	// Descend iteratively even into an element that was just converted. Its edit
	// touches only its own start tag, so an edit collected inside its body cannot
	// overlap. Unclosed markup nests each following element inside the last —
	// a run of unclosed <tr>/<td> or <br> can be thousands of levels deep — and
	// an iterative walk avoids call-stack exhaustion before preformat flattens it.
	cursor := root.Walk()
	defer cursor.Close()

	for {
		n := cursor.Node()
		if n.Kind() == "element" {
			tryConvertToSelfClosing(n, src, edits)
		}

		if cursor.GotoFirstChild() {
			continue
		}

		for !cursor.GotoNextSibling() {
			if !cursor.GotoParent() {
				return
			}
		}
	}
}

func tryConvertToSelfClosing(n *sitter.Node, src []byte, edits *[]preformatEdit) bool {
	var startTag *sitter.Node

	hasEndTag := false
	hasImplicitEnd := false

	for i := range n.ChildCount() {
		c := n.Child(i)
		switch c.Kind() {
		case "start_tag":
			startTag = c
		case "end_tag":
			hasEndTag = true
		case "implicit_end_tag":
			hasImplicitEnd = true
		}
	}

	if startTag == nil || hasEndTag || !hasImplicitEnd {
		return false
	}

	// Build the self-closing tag: replace ">" with " />"
	startText := string(src[startTag.StartByte():startTag.EndByte()])

	// Only an element that never has content. A <div> with no end tag here may
	// have it in another branch or another template.
	if !htmlVoidElements[strings.ToLower(startTagName(startText))] {
		return false
	}

	if !strings.HasSuffix(startText, ">") {
		return false
	}

	selfClosing := startText[:len(startText)-1] + " />"

	// Rewrite the start tag alone and leave the body where it is. Replacing the
	// whole element and re-appending its body came to the same text, but it
	// claimed the body's byte range, so no edit could be collected inside it on
	// the same pass. Keeping the edit narrow is what lets the walk carry on
	// through nested elements.
	*edits = append(*edits, preformatEdit{
		start:       startTag.StartByte(),
		end:         startTag.EndByte(),
		replacement: selfClosing,
	})

	return true
}

// startTagName is the element name in a start tag's text.
func startTagName(tag string) string {
	name := strings.TrimPrefix(tag, "<")
	if end := strings.IndexAny(name, " \t\r\n/>"); end >= 0 {
		name = name[:end]
	}

	return name
}
