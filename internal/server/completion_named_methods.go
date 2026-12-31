// Completion of a method that a string names for something to call.

package server

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/refs"
	"github.com/cfmleditor/clif/internal/resolve"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// namedMethodItems lists the methods that the string at a line and byte column
// can name: the method of a <cfinvoke>, `invoke( o, "sa" )` or `o[ "sa" ]()`.
// It reads the document with a method no component has written there, as
// receiverWhenFinished does, since an empty name is no call.
func (s *Server) namedMethodItems(content string, docURI uri.URI, line, char int) []protocol.CompletionItem {
	start := wordStart(content, line, char)
	if start < 1 || content[start-1] != '"' && content[start-1] != '\'' {
		return nil
	}

	end := start
	for end < len(content) && lex.IsIdent(content[end]) {
		end++
	}

	if end == len(content) || content[end] != content[start-1] || !namesMethod(content[:start-1], content[end+1:]) {
		return nil
	}

	s.ensureBeansLoaded()

	file := cfpath.FromURI(string(docURI))
	resolver := s.getResolver()
	pr := resolver.ParseFile(file, content[:start]+resolve.AnyMethod+content[end:], resolve.ParseSpec{Calls: true})

	call := refs.CallByName(file, pr, resolve.AnyMethod, start)
	if call == nil {
		return nil
	}

	if call.Variable == "" && call.Component == "" && len(call.Chain) == 0 {
		return s.memberItemsOf(resolver.ExtendsChain(file), memberItems{private: true, noThis: true})
	}

	var items []protocol.CompletionItem
	for _, target := range resolver.ReceiverOf(call, pr, filepath.Dir(file)).Files {
		items = appendNewItems(items, s.memberItemsOf(resolver.ExtendsChain(target), memberItems{noThis: true}))
	}

	return items
}

// namesMethod is whether a string between before and after may name a method,
// to parse nothing for any other.
func namesMethod(before, after string) bool {
	const maxLookback = 2048

	before = strings.TrimRight(before, " \t\r\n")

	switch {
	case strings.HasSuffix(before, "["):
		after, found := strings.CutPrefix(strings.TrimLeft(after, " \t"), "]")

		return found && strings.HasPrefix(strings.TrimLeft(after, " \t"), "(")
	case strings.HasSuffix(before, "="), strings.HasSuffix(before, ","):
		return lex.IndexFold(before[max(0, len(before)-maxLookback):], "invoke") >= 0
	default:
		return false
	}
}
