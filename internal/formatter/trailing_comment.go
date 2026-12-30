package formatter

import (
	"bytes"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

// A comment at the end of a line of code, `total = 0; // pence`, is about that
// line. On a line of its own it reads as being about the next, so it is kept
// where it was written.

// commentStart is where the text of the comment n starts: a tag comment's node
// takes in the whitespace before it.
func (f *Formatter) commentStart(n *sitter.Node) int {
	text := f.text(n)

	return int(n.StartByte()) + len(text) - len(strings.TrimLeft(text, " \t\r\n"))
}

// trailsCode reports whether the comment n is written after code on its line,
// with nothing after it: `total = 0; // pence`, but not `if ( a ) { // why`,
// which is about the block it opens.
func (f *Formatter) trailsCode(n *sitter.Node) bool {
	if strings.Contains(trimSpace(f.text(n)), "\n") {
		return false
	}

	rest := f.src[f.commentStart(n)+len(trimSpace(f.text(n))):]
	if nl := bytes.IndexByte(rest, '\n'); nl >= 0 {
		rest = rest[:nl]
	}

	if len(trimSpaceBytes(rest)) > 0 {
		return false
	}

	before := f.codeBefore(n)

	return len(before) > 0 && before[len(before)-1] != '{'
}

// codeBefore is what the source line of the comment n holds before it, without
// the blanks around it.
func (f *Formatter) codeBefore(n *sitter.Node) []byte {
	line := f.src[:f.commentStart(n)]

	return trimSpaceBytes(line[bytes.LastIndexByte(line, '\n')+1:])
}

// closesBlock reports whether a line of code ends by closing a block that it
// need not have opened: `}`, `});` or `</cfif>`.
func closesBlock(line []byte) bool {
	if line[len(line)-1] == '>' {
		at := bytes.LastIndexByte(line, '<')

		return at >= 0 && at+1 < len(line) && line[at+1] == '/'
	}

	return line[len(line)-1] == '}'
}

// writeTrailing writes the comment n, which is at the end of a line of code, at
// the end of the line that code was written to. It reports whether it did: not
// when that line ends in a comment that would swallow it, or when the code was
// one line and has become a block, whose last line the comment is not about.
func (f *Formatter) writeTrailing(n *sitter.Node) bool {
	if !f.attachTrailing(n) {
		return false
	}

	f.scriptWrite("\n")

	return true
}

// attachTrailing is writeTrailing without the line break after the comment.
func (f *Formatter) attachTrailing(n *sitter.Node) bool {
	if !f.trailsCode(n) {
		return false
	}

	out := bytes.TrimRight(f.out.Bytes(), "\n")
	line := trimSpaceBytes(out[bytes.LastIndexByte(out, '\n')+1:])

	before := f.codeBefore(n)

	// A `//` in the code before n is in a string, one the line has gained is not.
	slashes := []byte("//")
	if len(line) == 0 || line[len(line)-1] == '{' || bytes.Count(line, slashes) > bytes.Count(before, slashes) {
		return false
	}

	if (closesBlock(line) || closesBlock(before)) && !bytes.EqualFold(before, line) {
		return false
	}

	f.out.Truncate(len(out))
	f.scriptWrite(" " + trimSpace(f.text(n)))

	return true
}

// afterTag reports whether the last line written ends in a whole tag: one that
// closes itself, or an end tag. After `<cfif a>` a comment is about the body.
func (f *Formatter) afterTag() bool {
	out := bytes.TrimRight(f.out.Bytes(), "\n")
	line := trimSpaceBytes(out[bytes.LastIndexByte(out, '\n')+1:])

	return bytes.HasSuffix(line, []byte("/>")) || len(line) > 0 && line[len(line)-1] == '>' && closesBlock(line)
}
