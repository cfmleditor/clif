package parser

import (
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
)

// maxDeclarationText bounds what DeclarationText returns: a line of data can
// be thousands of bytes long.
const maxDeclarationText = 200

// DeclarationText is the declaration around the name at offset at, on that
// line: `variables.log = new Log()`, `required string title`, or a whole tag,
// `<cfset x = 1>`. One that goes on ends in "…". tag is whether it is a tag.
func DeclarationText(content string, at int) (text string, tag bool) {
	if at < 0 || at > len(content) {
		return "", false
	}

	start := strings.LastIndexByte(content[:at], '\n') + 1

	end := len(content)
	if i := strings.IndexByte(content[at:], '\n'); i >= 0 {
		end = at + i
	}

	line := content[start:end]
	at -= start

	if lt := strings.LastIndexByte(line[:at], '<'); lt >= 0 && lex.HasPrefixFold(line[lt+1:], "cf") {
		text, tag = line[lt:], true
	} else {
		text = line[declarationStart(line, at):]
	}

	cut, open := declarationEnd(text, tag)
	text = strings.TrimSpace(text[:cut])

	if len(text) > maxDeclarationText {
		text, open = strings.ToValidUTF8(text[:maxDeclarationText], ""), true
	}

	if open {
		text += " …"
	}

	return text, tag
}

// declarationStart is where the words before the name at offset at begin: its
// scope, `var`, a type and `required`, or, for one in quotes, the statement it
// is an attribute of, `property name="dao"`.
func declarationStart(line string, at int) int {
	if at > 0 && (line[at-1] == '"' || line[at-1] == '\'') {
		return strings.LastIndexAny(line[:at], ";{}") + 1
	}

	for at > 0 && (lex.IsIdent(line[at-1]) || strings.IndexByte(". \t", line[at-1]) >= 0) {
		at--
	}

	return at
}

// declarationEnd is where the declaration that text starts with ends, and
// whether its line ends before it does.
func declarationEnd(text string, tag bool) (end int, open bool) {
	depth, quote := 0, byte(0)

	for i := range len(text) {
		c := text[i]

		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case tag:
			if c == '>' {
				return i + 1, false
			}
		case strings.IndexByte("([{", c) >= 0:
			depth++
		case strings.IndexByte(")]}", c) >= 0:
			if depth == 0 {
				return i, false
			}

			depth--
		case depth == 0 && (c == ';' || c == ','):
			return i, false
		case c == '/' && strings.HasPrefix(text[i:], "//"):
			return i, depth > 0
		}
	}

	return len(text), tag || depth > 0 || quote != 0
}
