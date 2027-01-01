package formatter

import (
	"bytes"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

// LineSpan is an inclusive span of source lines, counted from 0.
type LineSpan struct{ First, Last int }

// MovedBlocks is the source lines of each block the formatter indents as one:
// the body of a <script> or <style>, and a comment of several lines. What the
// lines have in common is swapped for the block's own indentation and the rest
// is kept, so moving some of a block's lines and not the others loses how they
// stood to each other, and formatting again cannot bring that back.
func MovedBlocks(src []byte, tree *sitter.Tree) []LineSpan {
	if tree == nil {
		return nil
	}

	root := tree.RootNode()
	if root == nil {
		return nil
	}

	var (
		out      []LineSpan
		lastByte uint
		lastLine int
	)

	lineAt := func(offset uint) int {
		if offset >= lastByte {
			lastLine += bytes.Count(src[lastByte:offset], []byte{'\n'})
			lastByte = offset

			return lastLine
		}

		return bytes.Count(src[:offset], []byte{'\n'})
	}

	add := func(from, to uint) {
		if from > to || to > uint(len(src)) {
			return
		}

		text := src[from:to]
		from += uint(len(text) - len(bytes.TrimLeft(text, asciiSpace)))
		text = bytes.Trim(text, asciiSpace)

		if n := bytes.Count(text, []byte{'\n'}); n > 0 {
			first := lineAt(from)
			out = append(out, LineSpan{First: first, Last: first + n})
		}
	}

	var walk func(n *sitter.Node)

	walk = func(n *sitter.Node) {
		if n == nil {
			return
		}

		switch n.Kind() {
		case "style_element", "script_element":
			// A CFML tag in the body is a node of its own, so the body is all
			// that stands between the tags.
			from, to := n.StartByte(), n.EndByte()

			for i := range n.ChildCount() {
				c := n.Child(i)
				if c == nil {
					continue
				}

				switch c.Kind() {
				case "start_tag", "self_closing_tag":
					from = c.EndByte()
				case "end_tag":
					to = c.StartByte()
				}
			}

			add(from, to)

			return
		case "comment", "cf_comment":
			add(n.StartByte(), n.EndByte())

			return
		}

		for i := range n.ChildCount() {
			walk(n.Child(i))
		}
	}

	walk(root)

	return out
}
