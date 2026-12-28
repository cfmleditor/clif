package server

import (
	"fmt"
	"strings"

	"github.com/cfmleditor/clif/internal/docs"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/protocol"
)

// tagHover documents a built-in tag.
func tagHover(e *docs.Entry) *protocol.Hover {
	return markdownHover(fmt.Sprintf("```cfml\n<%s>\n```\n\n%s", e.Name, e.Doc()))
}

func markdownHover(value string) *protocol.Hover {
	return &protocol.Hover{Contents: &protocol.MarkupContent{Kind: protocol.MarkupKindMarkdown, Value: value}}
}

// tagAttributeHover documents the attribute whose name is at line and char, in
// a built-in tag (`<cfhttp method="get">`), or nil.
func tagAttributeHover(content string, line, char int) *protocol.Hover {
	// Finding the tag reads the page; a name is an attribute's where a value
	// follows it.
	if !valueFollows(content, line, char) {
		return nil
	}

	tag, attr := parser.TagAttrAt(content, wordOffset(content, line, char))

	return attributeHover(tag, attr)
}

// scriptTagHover documents the tag written in script whose name is at line and
// char (`lock name="l" { … }`, `transaction { … }`), or the attribute of one,
// or nil.
func scriptTagHover(content string, line, char int) *protocol.Hover {
	tag, attr := parser.ScriptTagAt(content, wordOffset(content, line, char))
	if tag == "" {
		return nil
	}

	if !lex.HasPrefixFold(tag, "cf") {
		tag = "cf" + tag
	}

	if attr != "" {
		return attributeHover(tag, attr)
	}

	if e, ok := docs.LookupTag(tag); ok {
		return tagHover(e)
	}

	return nil
}

// wordOffset is where the word at char of line begins: a cursor at its end is
// on it too.
func wordOffset(content string, line, char int) int {
	at := parser.PositionToOffset(content, line, 0) + char
	for at > 0 && at <= len(content) && parser.IsWordChar(content[at-1]) {
		at--
	}

	return at
}

// valueFollows reports whether the word at char of line has an "=" after it.
func valueFollows(content string, line, char int) bool {
	text := parser.LineTextAt(content, line)

	end := min(char, len(text))
	for end < len(text) && parser.IsWordChar(text[end]) {
		end++
	}

	return strings.HasPrefix(strings.TrimLeft(text[end:], " \t"), "=")
}

// attributeHover documents attribute attr of the built-in tag named tag, or
// nil when the docs list none of that name.
func attributeHover(tag, attr string) *protocol.Hover {
	params := docs.TagParams(tag)

	for i := range params {
		p := &params[i]
		if !strings.EqualFold(p.Name, attr) {
			continue
		}

		var b strings.Builder

		typ := p.Type
		if typ == "" {
			typ = "any"
		}

		fmt.Fprintf(&b, "**%s** `%s`", p.Name, typ)

		if p.Required {
			b.WriteString(" *(required)*")
		}

		fmt.Fprintf(&b, " — attribute of `<%s>`", strings.ToLower(tag))

		if p.Description != "" {
			b.WriteString("\n\n" + p.Description)
		}

		if len(p.Values) > 0 {
			b.WriteString("\n\n**Values:** `" + strings.Join(p.Values, "`, `") + "`")
		}

		return markdownHover(b.String())
	}

	return nil
}
