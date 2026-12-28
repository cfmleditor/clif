package server

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// structKeyItems are the keys the document names of the struct before the dot
// at the cursor, a variable's (`opts.`) or one inside it (`opts.user.`):
// written in a literal, set, or read. None when what is there is no variable
// the document declares.
func (s *Server) structKeyItems(docURI uri.URI, content string, line, char int) []protocol.CompletionItem {
	lines := parser.NewLineTable(content)

	lineStart, ok := lines.Start(line)
	if !ok {
		return nil
	}

	dot := lineStart + char - 1

	start := dot
	for start > lineStart && (lex.IsIdent(content[start-1]) || content[start-1] == '.') {
		start--
	}

	path := strings.Split(content[start:dot], ".")

	scope, scoped := parser.ScopeForPrefix(path[0])
	if scoped {
		start += len(path[0]) + 1
		path = path[1:]
	}

	// `f().user.` is another value's, and `a..` nothing.
	if len(path) == 0 || slices.Contains(path, "") {
		return nil
	}

	q, ok := s.newVarQuery(path[0], content, docURI, lines, line, start-lineStart)
	if !ok {
		return nil
	}

	uses, _ := q.occurrences(scoped, scope)

	// A bracket still open, `save( opts.`, hides the function's end: read it
	// with nothing else on the line.
	if len(uses) == 0 {
		end := len(content)
		if next, ok := lines.Start(line + 1); ok {
			end = next
		}

		nameEnd := start + len(path[0])
		alone := content[:lineStart] + blank(content[lineStart:start]) + content[start:nameEnd] + blank(content[nameEnd:end]) + content[end:]

		if q, ok = s.newVarQuery(path[0], alone, docURI, lines, line, start-lineStart); ok {
			uses, _ = q.occurrences(scoped, scope)
		}
	}

	files := []fileUses{{content: content, uses: uses}}

	// One that a component this extends sets.
	if len(uses) == 0 {
		if inherited := s.inheritedUses(docURI, q, scoped, scope); inherited != nil {
			files = inherited
		}
	}

	var keys []string

	for i, f := range files {
		at := -1
		if i == 0 {
			at = dot
		}

		for _, key := range parser.StructKeys(f.content, f.uses, path[1:], at) {
			if !lex.ContainsFold(keys, key) {
				keys = append(keys, key)
			}
		}
	}

	items := make([]protocol.CompletionItem, 0, len(keys))

	for _, key := range keys {
		items = append(items, protocol.CompletionItem{
			Label:    key,
			Kind:     protocol.CompletionItemKindField,
			Detail:   optStr("struct key"),
			SortText: optStr("0" + key),
		})
	}

	return items
}

// blank is text with a space for all but its line ends.
func blank(text string) string {
	out := []byte(text)
	for i, c := range out {
		if c != '\n' && c != '\r' {
			out[i] = ' '
		}
	}

	return string(out)
}
