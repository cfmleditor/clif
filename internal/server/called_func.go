package server

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/resolve"
	"go.lsp.dev/uri"
)

// calledParse is a document parsed for its calls, kept for the next question
// about one: an editor asks for the hover, the definition and the signature of
// a call in turn, and for a hover at each place the mouse rests.
type calledParse struct {
	docURI     uri.URI
	content    string
	generation uint64
	pr         *parser.ParseResult
}

// calledFunc is the function the call whose name starts at byte at of content
// reaches, as the unresolved report, the code map and find-references follow it
// (ResolveCallTarget), or nil when at holds no call or the call is not followed
// to a declaration. The features that point at a call ask here first. Each had
// a lookup of its own, by the text before the name, which answered for the
// wrong component on `a.getRole().getRole()` and not at all on much the report
// resolves.
//
// The caller holds the document's lock (lockDoc): the parse is kept, and
// resolving a call memoises into it.
func (s *Server) calledFunc(docURI uri.URI, content string, at int) *parser.FunctionDef {
	end := at
	for end < len(content) && lex.IsIdent(content[end]) {
		end++
	}

	if at < 0 || end == at || !strings.HasPrefix(strings.TrimLeft(content[end:], " \t\r\n"), "(") {
		return nil
	}

	file := cfpath.FromURI(string(docURI))
	if file == "" {
		return nil
	}

	pr, calls := s.callsAround(docURI, file, content, at)

	for i := range calls {
		call := &calls[i]
		if !call.HasSpan || int(call.StartByte) != at {
			continue
		}

		// `var widget.render()` is recorded as a bare render: what is written
		// before the dot says otherwise.
		if call.Variable == "" && call.Component == "" && len(call.Chain) == 0 && at > 0 && content[at-1] == '.' {
			if q := qualifierBeforeOffset(content, at); !strings.EqualFold(q, "super") && !isVariableScope(q) {
				return nil
			}
		}

		return s.targetFunc(call, pr, filepath.Dir(file))
	}

	return nil
}

// callsAround is the calls of the function around byte at, or, outside any,
// those of the file outside its functions, with the parse they are typed by.
//
// In a function they come from the document's own parse, which every edit keeps
// up to date and which reads that one body: signature help asks at each
// keystroke. It records no calls outside functions, so those take a parse of
// their own, kept until the text or the index changes.
func (s *Server) callsAround(docURI uri.URI, file, content string, at int) (*parser.ParseResult, []parser.CallSite) {
	line := strings.Count(content[:at], "\n")

	if pr := s.parseResultOf(docURI); pr != nil && pr.Content == content {
		if scope := pr.FuncScopeAt(line); scope.Start >= 0 {
			calls := pr.FuncCalls(scope.Start, scope.End)

			return pr, calls
		}
	}

	pr := s.callsParse(docURI, file, content)
	if scope := pr.FuncScopeAt(line); scope.Start >= 0 {
		calls := pr.FuncCalls(scope.Start, scope.End)

		return pr, calls
	}

	return pr, pr.Calls
}

// callsParse parses content for its calls, or answers with the last such parse
// while neither the text nor anything indexed has changed.
func (s *Server) callsParse(docURI uri.URI, file, content string) *parser.ParseResult {
	generation := s.index.Generation()

	s.mu.RLock()
	last := s.lastCalled
	s.mu.RUnlock()

	if last.pr != nil && last.docURI == docURI && last.generation == generation && last.content == content {
		return last.pr
	}

	s.ensureBeansLoaded()

	text := content
	if cfpath.IsBinary(text) {
		text = ""
	}

	pr := s.getResolver().ParseFile(file, text, resolve.ParseSpec{Calls: true})

	s.mu.Lock()
	s.lastCalled = calledParse{docURI: docURI, content: content, generation: generation, pr: pr}
	s.mu.Unlock()

	return pr
}

// targetFunc is the declaration call resolves to, or nil.
func (s *Server) targetFunc(call *parser.CallSite, pr *parser.ParseResult, dir string) *parser.FunctionDef {
	target, reason := s.getResolver().ResolveCallTarget(call, pr, dir)
	if reason != "" || !target.Kind.Definite() || target.URI == "" {
		return nil
	}

	if def := s.index.FunctionInFile(target.URI, target.FuncName); def != nil {
		return def
	}

	// A bundled framework's API, or a file outside what is indexed.
	path := cfpath.FromURI(string(target.URI))

	def := s.getResolver().ResolveFunc(path, target.FuncName, dir)
	if def != nil && def.URI != target.URI {
		return nil
	}

	return def
}

// calledFuncAt is calledFunc for the word at a line and byte column.
func (s *Server) calledFuncAt(docURI uri.URI, content string, line, char int) *parser.FunctionDef {
	at := parser.PositionToOffset(content, line, 0) + char
	if at > len(content) {
		return nil
	}

	for at > 0 && lex.IsIdent(content[at-1]) {
		at--
	}

	return s.calledFunc(docURI, content, at)
}
