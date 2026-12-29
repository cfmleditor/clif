package parser

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/cfmleditor/clif/internal/lex"
)

// TextBeforeCursor returns all content from the start of the document up to the cursor position.
func TextBeforeCursor(content string, line, char int) string {
	offset := 0
	for range line {
		idx := strings.IndexByte(content[offset:], '\n')
		if idx < 0 {
			return content
		}

		offset += idx + 1
	}

	end := min(offset+char, len(content))

	return content[:end]
}

// PositionAt converts a byte offset in content to a zero-based LSP line and
// character.
func PositionAt(content string, offset int) (line, char int) {
	if offset > len(content) {
		offset = len(content)
	}

	lastNL := -1

	for i := range offset {
		if content[i] == '\n' {
			line++
			lastNL = i
		}
	}

	return line, offset - lastNL - 1
}

// lastTagOpen is the last `<` of text that may open a tag, or -1: one that a
// name follows, or nothing yet. That of `a < b`, `a <= b` and `a <5` compares.
func lastTagOpen(text string) int {
	for end := len(text); end > 0; {
		i := strings.LastIndexByte(text[:end], '<')
		if i < 0 {
			return -1
		}

		if i+1 == len(text) || lex.IsASCIILetter(text[i+1]) || text[i+1] == '_' || text[i+1] == '/' || text[i+1] == '!' {
			return i
		}

		end = i
	}

	return -1
}

// FindCurrentAttr returns the attribute name the cursor is currently inside
// (i.e., after name="...|...) within an open tag.
func FindCurrentAttr(content string, line, char int) string {
	textBefore := TextBeforeCursor(content, line, char)

	lastOpen := lastTagOpen(textBefore)
	if lastOpen == -1 {
		return ""
	}

	afterOpen := textBefore[lastOpen:]
	inSingle := false
	inDouble := false
	lastEq := -1

	for i, ch := range afterOpen {
		switch {
		case ch == '=' && !inSingle && !inDouble:
			lastEq = i
		case ch == '"' && !inSingle:
			inDouble = !inDouble
		case ch == '\'' && !inDouble:
			inSingle = !inSingle
		}
	}

	if lastEq == -1 {
		return ""
	}

	before := strings.TrimRight(afterOpen[:lastEq], " \t")
	start := strings.LastIndexAny(before, " \t\r\n") + 1

	return toLowerASCII(before[start:])
}

// IsTypingTagName returns true if the cursor is inside an incomplete tag name (e.g. "<cfif").
func IsTypingTagName(content string, line, char int) bool {
	textBefore := TextBeforeCursor(content, line, char)

	lastOpen := lastTagOpen(textBefore)
	if lastOpen == -1 {
		return false
	}

	after := textBefore[lastOpen:]
	if strings.Contains(after, ">") {
		return false
	}

	rest := after[1:]
	if rest == "" || rest[0] == '/' || rest[0] == '!' {
		return false
	}

	if strings.ContainsAny(rest, " \t\r\n/>") {
		return false
	}

	return true
}

// IsSpecialTag returns true for tags that hold an expression rather than
// attributes, and for <cfelse>, which holds nothing.
func IsSpecialTag(name string) bool {
	switch name {
	case "cfset", "cfif", "cfelse", "cfelseif", "cfreturn":
		return true
	}

	return false
}

// IsSubordinateTag returns true for tags that share another tag's closing tag
// (e.g. cfelse and cfelseif are closed by </cfif>).
func IsSubordinateTag(name string) bool {
	switch name {
	case "cfelse", "cfelseif":
		return true
	}

	return false
}

// IsVoidTag returns true for self-closing tags that have no closing tag.
func IsVoidTag(name string) bool {
	switch name {
	case "cfparam", "cfreturn", "cfargument", "cfproperty", "cfrethrow", "cfthrow", "cfschedule", "cfhttpparam", "cfqueryparam", "cftimer", "cfflush", "cfcache", "cflogout", "cfprocessingdirective", "cfzipelement",
		"cfbreak", "cfcontinue", "cfabort", "cfexit", "cfinclude", "cflocation", "cfheader", "cfdump",
		"cfcontent", "cfcookie", "cflog", "cffile", "cfdirectory", "cfsetting", "cfwddx",
		"cfhtmlhead", "cfhtmlbody", "cfauthenticate", "cfntauthenticate", "cfreportparam",
		"cfprocparam", "cfprocresult", "cfinvokeargument", "cfspreadsheet", "cfpdfparam",
		"cfpdfformparam", "cfpdfsubform", "cfmailparam", "cfgridrow", "cfgridupdate", "cfimage",
		"cftreeitem", "cfmenuitem", "cfmaplocation", "cfpresenteritem", "cfimport", "cftrace",
		"cfgridcolumn",
		"area", "base", "br", "col", "embed", "hr", "img", "input", "link", "meta", "source", "track", "wbr":
		return true
	}

	return false
}

// FindUnclosedTags scans the document from startLine to the cursor and returns tag names
// that have been opened but not yet closed, most recent first.
func FindUnclosedTags(content string, startLine, line, char int) []string {
	text := TextBeforeCursor(content, line, char)

	if startLine > 0 {
		offset := 0
		for range startLine {
			idx := strings.IndexByte(text[offset:], '\n')
			if idx < 0 {
				offset = len(text)

				break
			}

			offset += idx + 1
		}

		text = text[offset:]
	}

	var stack []string

	openCount := map[string]int{}
	lastGT := strings.LastIndexByte(text, '>')
	i := 0

	for i < len(text) {
		idx := strings.IndexByte(text[i:], '<')
		if idx == -1 {
			break
		}

		i += idx + 1
		if i >= len(text) {
			break
		}

		if text[i] == '/' {
			i++

			end := strings.IndexAny(text[i:], "> \t\r\n")
			if end == -1 {
				break
			}

			stack = popUnclosedTag(stack, openCount, toLowerASCII(text[i:i+end]))
			i += end

			continue
		}

		end := strings.IndexAny(text[i:], " \t\r\n/>")
		if end == -1 {
			break
		}

		name := toLowerASCII(text[i : i+end])
		if name == "" || name[0] == '!' || name == "cfset" || IsSubordinateTag(name) || IsVoidTag(name) {
			i += end

			continue
		}

		closeIdx := -1
		if i < lastGT {
			closeIdx = strings.IndexByte(text[i:], '>')
		}

		if closeIdx > 0 && text[i+closeIdx-1] == '/' {
			i += closeIdx + 1

			continue
		}

		stack = append(stack, name)
		openCount[name]++

		if closeIdx != -1 {
			i += closeIdx + 1
		} else {
			i += end
		}
	}

	for i, j := 0, len(stack)-1; i < j; i, j = i+1, j-1 {
		stack[i], stack[j] = stack[j], stack[i]
	}

	return stack
}

func popUnclosedTag(stack []string, openCount map[string]int, closeName string) []string {
	if openCount[closeName] == 0 {
		return stack
	}

	for j, s := range slices.Backward(stack) {
		if s == closeName {
			openCount[closeName]--

			return append(stack[:j], stack[j+1:]...)
		}
	}

	return stack
}

func toLowerASCII(s string) string {
	var b strings.Builder

	for i := range len(s) {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}

		b.WriteByte(c)
	}

	return b.String()
}

// IsClosingTagContext returns true if the cursor is after "</", or in the name
// that follows it.
func IsClosingTagContext(content string, line, char int) bool {
	textBefore := TextBeforeCursor(content, line, char)

	end := len(textBefore)
	for end > 0 && (lex.IsWord(textBefore[end-1]) || textBefore[end-1] == ':') {
		end--
	}

	return strings.HasSuffix(textBefore[:end], "</")
}

// IsInsideHashExpr returns true if the cursor is inside a #...# expression.
func IsInsideHashExpr(content string, line, char int) bool {
	textBefore := TextBeforeCursor(content, line, char)
	boundary := strings.LastIndex(textBefore, ">")
	lastOpen := strings.LastIndex(textBefore, "<")

	if lastOpen > boundary {
		boundary = lastOpen
	}

	if boundary == -1 {
		boundary = 0
	}

	lastNL := strings.LastIndex(textBefore, "\n")
	if lastNL > boundary {
		boundary = lastNL
	}

	return strings.Count(textBefore[boundary:], "#")%2 == 1
}

// IsInsideTagHash reports whether the cursor is in a `#...#` of the tag around
// it, begun on its line or an earlier one.
func IsInsideTagHash(content string, line, char int) bool {
	before := TextBeforeCursor(content, line, char)

	open := lastTagOpen(before)

	return open >= 0 && strings.Count(before[open:], "#")%2 == 1
}

// IsInsideAttrValue returns true if the cursor is inside a quoted attribute value.
func IsInsideAttrValue(content string, line, char int) bool {
	textBefore := TextBeforeCursor(content, line, char)

	lastOpen := lastTagOpen(textBefore)
	if lastOpen == -1 {
		return false
	}

	afterOpen := textBefore[lastOpen:]
	if strings.Contains(afterOpen, ">") {
		return false
	}

	inSingle := false
	inDouble := false

	for _, ch := range afterOpen {
		switch {
		case ch == '"' && !inSingle:
			inDouble = !inDouble
		case ch == '\'' && !inDouble:
			inSingle = !inSingle
		}
	}

	return inSingle || inDouble
}

// FindEnclosingTag scans backwards from the cursor to find the tag name
// if the cursor is inside an open CFML tag (after the tag name and a space).
func FindEnclosingTag(content string, line, char int) string {
	textBefore := TextBeforeCursor(content, line, char)

	lastOpen := lastTagOpen(textBefore)
	if lastOpen == -1 {
		return ""
	}

	afterOpen := textBefore[lastOpen:]
	if strings.Contains(afterOpen, ">") {
		return ""
	}

	rest := strings.TrimLeft(afterOpen[1:], " \t")

	tagEnd := strings.IndexAny(rest, " \t\r\n/>")
	if tagEnd == -1 {
		return ""
	}

	tagName := strings.ToLower(rest[:tagEnd])
	if tagName == "" || tagName[0] == '/' {
		return ""
	}

	return tagName
}

// WordBeforeDot returns the identifier immediately before the dot at the cursor position.
func WordBeforeDot(content string, line, char int) string {
	lineText := LineTextAt(content, line)
	if lineText == "" && line > 0 {
		return ""
	}

	dotPos := char - 1
	if dotPos < 1 || dotPos >= len(lineText) || lineText[dotPos] != '.' {
		return ""
	}

	end := dotPos

	start := end - 1
	for start >= 0 && IsWordChar(lineText[start]) {
		start--
	}

	start++
	if start == end {
		return ""
	}

	return lineText[start:end]
}

// PositionToOffset converts an LSP position to a byte offset in content.
//
// char counts UTF-16 code units, which is what an LSP character offset is
// unless the client negotiated otherwise — and this server negotiates nothing.
// It used to be added to the line's start as a byte count, so an edit on a line
// holding a non-ASCII character before it landed that many bytes early: an
// accented name, a curly quote in a comment, an emoji in a string. didChange
// applies every keystroke through here, so the server's copy of the document
// then disagreed with the editor's for the rest of the session, and every
// answer on the lines after it was computed from text the user never wrote.
//
// A char past the end of its line stops at the line's end, as the protocol
// says it should, rather than running on into the next line.
func PositionToOffset(content string, line, char int) int {
	offset := 0
	for range line {
		idx := strings.IndexByte(content[offset:], '\n')
		if idx < 0 {
			return len(content)
		}

		offset += idx + 1
	}

	for units := 0; units < char && offset < len(content); {
		if b := content[offset]; b < utf8.RuneSelf {
			if b == '\n' {
				break
			}

			units++
			offset++

			continue
		}

		r, size := utf8.DecodeRuneInString(content[offset:])
		units += utf16Units(r)
		offset += size
	}

	return offset
}

// utf16Units is how many UTF-16 code units r takes: two for a rune outside the
// Basic Multilingual Plane, one for anything else.
func utf16Units(r rune) int {
	if r > 0xFFFF {
		return 2
	}

	return 1
}

// ApplyEdit replaces a range in content with newText.
func ApplyEdit(content string, startLine, startChar, endLine, endChar int, newText string) string {
	offset := PositionToOffset(content, startLine, startChar)
	endOffset := PositionToOffset(content, endLine, endChar)

	return content[:offset] + newText + content[endOffset:]
}
