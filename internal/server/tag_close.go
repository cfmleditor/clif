package server

import (
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
)

// openTag is a tag a line has begun and not closed.
type openTag struct {
	quote   byte // the quote its attribute value is in, or 0
	comment bool
}

// openTagsAt are the tags lineText opens and leaves open at byte column end,
// outermost first: in `<option <cfif x` both. A tag begun on an earlier line
// is not seen.
func openTagsAt(lineText string, end int) []openTag {
	var (
		local [8]openTag
		tags  = local[:0]
	)

	for i := range end {
		c := lineText[i]

		var top *openTag
		if n := len(tags); n > 0 {
			top = &tags[n-1]
		}

		switch {
		case top != nil && top.comment:
			if c == '>' && i >= 2 && lineText[i-2:i] == "--" {
				tags = tags[:len(tags)-1]
			}
		case top != nil && top.quote != 0:
			if c == top.quote {
				top.quote = 0
			} else if c == '<' && startsCFTag(lineText[i:]) {
				tags = append(tags, openTag{})
			}
		case c == '<' && startsTag(lineText[i:]):
			tags = append(tags, openTag{comment: len(lineText)-i >= 4 && lineText[i:i+4] == "<!--"})
		case top != nil && lex.IsQuote(c):
			top.quote = c
		case top != nil && c == '>' && lineText[i-1] != '=':
			tags = tags[:len(tags)-1]
		}
	}

	return tags
}

func startsTag(s string) bool {
	return len(s) > 1 && (s[1] == '/' || s[1] == '!' || lex.IsWordStart(s[1]))
}

func startsCFTag(s string) bool {
	return lex.HasPrefixFold(s, "<cf") || lex.HasPrefixFold(s, "</cf")
}

// gtClosesTag reports whether the `>` just typed, before byte column char,
// closes a tag, and the tags around that one that are still open. Each of those
// needs a `>` of its own: in `<option <cfif x>|>` the second is the option's.
func gtClosesTag(lineText string, char int) (around []openTag, ok bool) {
	if char < 2 || char > len(lineText) || lineText[char-1] != '>' {
		return nil, false
	}

	tags := openTagsAt(lineText, char-1)
	if len(tags) == 0 {
		return nil, false
	}

	top := tags[len(tags)-1]

	// The `>` of an arrow function closes nothing.
	if top.quote != 0 || !top.comment && lineText[char-2] == '=' {
		return nil, false
	}

	return tags[:len(tags)-1], true
}

// maxTagLookback bounds how far above a line openTagAbove reads.
const maxTagLookback = 4096

// openTagAbove reports whether a tag begun above line is still open at byte
// column char of it, so that a `>` further on may be that tag's:
//
//	<input type="checkbox"
//	    <cfif x>checked</cfif|>>
//
// It is asked only once an edit is about to take a `>` away, and errs towards
// leaving it.
func openTagAbove(content string, line, char int) bool {
	start := lineStartOffset(content, line)
	from := max(0, start-maxTagLookback)

	text := content[from:min(start+char-1, len(content))]

	for i := range min(start-from, len(text)) {
		// A tag that spans several lines begins its own.
		if text[i] != '<' || !startsTag(text[i:]) || !beginsLine(text[:i]) {
			continue
		}

		// The last one open is the tag just closed.
		if len(openTagsAt(text[i:], len(text)-i)) > 1 {
			return true
		}
	}

	return false
}

// beginsLine reports whether only blanks stand between before's end and the
// start of its last line.
func beginsLine(before string) bool {
	before = strings.TrimRight(before, " \t")

	return before == "" || before[len(before)-1] == '\n'
}
