package server

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/lex"
	cflog "github.com/cfmleditor/clif/internal/log"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/vfs"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// unscopedSearchOrder is where CFML looks for a name written without a scope,
// and so where this looks too.
//
// Abridged from the engine's real order, which also takes in thread, cffile and
// a few others this parser does not record. What matters is that local and
// arguments come before variables, and variables before the request scopes: a
// function with `var total` and a page with `url.total` must resolve the bare
// `total` inside that function to its own, or go-to-definition sends the reader
// somewhere the value never came from.
var unscopedSearchOrder = []parser.Scope{
	parser.ScopeLocal,
	parser.ScopeArguments,
	parser.ScopeVariables,
	parser.ScopeThis,
	parser.ScopeURL,
	parser.ScopeForm,
	parser.ScopeCookie,
	parser.ScopeCGI,
	parser.ScopeClient,
}

// crossFileScopes name a scope whose declarations usually live in another file.
// `application.x` is written in Application.cfc's onApplicationStart and read
// everywhere; `server.x` is written in Server.cfc. A definition search that
// stopped at the current file would answer nothing for exactly the scopes whose
// whole point is that they are shared.
var crossFileScopes = map[parser.Scope][]string{
	parser.ScopeApplication: {"Application.cfc", "Application.cfm"},
	parser.ScopeRequest:     {"Application.cfc", "Application.cfm"},
	parser.ScopeSession:     {"Application.cfc", "Application.cfm"},
	parser.ScopeServer:      {"Server.cfc"},
}

// resolveVariableDef answers a cursor sitting on a variable rather than a
// function or a component.
//
// It runs before the function-name lookup, and declines rather than guesses:
// everything it cannot place falls through to the paths that were there before,
// so a name it does not recognise costs one scan of the document's declarations
// and nothing else.
func (s *Server) resolveVariableDef(content string, line, char int, word string, docURI uri.URI) []protocol.Location {
	if !s.Features.VariableDefinitions || word == "" || isCallAt(content, line, char) {
		return nil
	}

	qualifier := parser.QualifierBeforeWord(content, line, char)

	scope, scoped := parser.Scope(0), false
	if qualifier != "" {
		scope, scoped = parser.ScopeForPrefix(qualifier)
		if !scoped {
			// A qualifier that is not a scope is a receiver — `widget.size` is a
			// property of something, not a variable, and the component paths
			// handle it.
			return nil
		}
	}

	vars := s.documentVars(docURI, content)

	if lines := parser.NewLineTable(content); !scoped {
		if start, ok := lines.Start(line); ok {
			vars = visibleVars(vars, content, s.functionSpansOfDoc(docURI, content), lines, start+char, word)
		}
	}

	if loc := matchVarInFile(vars, word, line, scoped, scope, docURI, content); loc != nil {
		// `save( title=1 )` names an argument of save's.
		if !scoped && namesArgument(content, line, char) && !s.isVariableUse(content, line, char, word, docURI) {
			return nil
		}

		return []protocol.Location{*loc}
	}

	if !scoped && namesArgument(content, line, char) {
		return nil
	}

	if loc := s.inheritedVarDef(docURI, word, scoped, scope); loc != nil {
		return []protocol.Location{*loc}
	}

	// Only the shared scopes are worth another file: they are the ones declared
	// somewhere other than where they are read.
	if !scoped {
		return s.writtenVarDef(docURI, content, word, line, scoped, scope)
	}

	// This is the one path here that reads files it was not given, and it does
	// so once per workspace root. A workspace with dozens of roots — an editor
	// sends every folder, not the handful the config lists — turns one
	// go-to-definition into dozens of reads and parses, so it is worth being
	// able to see on its own.
	start := time.Now()
	locs := s.crossFileVarDef(scope, word, docURI)

	// Set by another function of this file: a component's `variables.dao`, or
	// a `session.user` that none of the files that usually set one does.
	if len(locs) == 0 {
		if best := varDeclElsewhere(vars, word, scope, content); best != nil {
			if loc := varLocation(docURI, content, *best, word); loc != nil {
				locs = []protocol.Location{*loc}
			}
		}
	}

	if d := time.Since(start); d > 50*time.Millisecond {
		s.log.Warn("slow cross-file variable lookup",
			cflog.String("word", word),
			cflog.String("scope", parser.ScopeName(scope)),
			cflog.Duration("dur", d),
			cflog.Int("roots", len(s.searchRoots())))
	}

	if len(locs) == 0 {
		return s.writtenVarDef(docURI, content, word, line, scoped, scope)
	}

	return locs
}

// writtenVarDef is where the document writes a variable that nothing declares:
// `rc.total = 1` in a view, or `param numeric n = 0;`.
func (s *Server) writtenVarDef(docURI uri.URI, content, word string, line int, scoped bool, scope parser.Scope) []protocol.Location {
	if loc := matchVarInFile(s.documentParse(docURI, content).Writes(word), word, line, scoped, scope, docURI, content); loc != nil {
		return []protocol.Location{*loc}
	}

	return nil
}

// matchVarInFile finds the declaration in this document, if it is here.
//
// One pass over the declarations, not one per scope. An unscoped name has nine
// scopes to try, and asking each in turn walked every declaration in the file
// nine times — on a 64,000-line component that is 10,497 of them, and the answer
// is usually in the first scope or nowhere. The pass collects the best candidate
// for every scope at once; the search order then only decides which of them to
// return.
func matchVarInFile(vars []parser.VarDef, word string, line int, scoped bool, scope parser.Scope, docURI uri.URI, content string) *protocol.Location {
	// A scope-qualified name has exactly one scope to look in, so it takes the
	// single-scope walk: the per-scope version would allocate two slices and
	// prepare a lookup table to answer a question about one of them.
	if scoped {
		if best := bestVarDecl(vars, word, scope, line); best != nil {
			return varLocation(docURI, content, *best, word)
		}

		return nil
	}

	best := bestVarDeclPerScope(vars, word, unscopedSearchOrder, line)
	for i, sc := range unscopedSearchOrder {
		if best[i] == nil && sc == parser.ScopeVariables {
			best[i] = varDeclElsewhere(vars, word, sc, content)
		}

		if best[i] != nil {
			return varLocation(docURI, content, *best[i], word)
		}
	}

	return nil
}

// varDeclElsewhere is the first declaration of a variable in a scope that
// every function of the file shares, whichever function it is in: a component's
// init() sets variables.dao, and the others read it. nil for local and
// arguments, which are each function's own.
func varDeclElsewhere(vars []parser.VarDef, name string, scope parser.Scope, content string) *parser.VarDef {
	if scope == parser.ScopeLocal || scope == parser.ScopeArguments {
		return nil
	}

	var (
		found []*parser.VarDef
		own   = map[int]bool{} // the functions with a local or argument of the name
	)

	for i := range vars {
		v := &vars[i]

		switch {
		case !strings.EqualFold(v.Name, name):
		case v.Scope == scope:
			found = append(found, v)
		case v.Scope == parser.ScopeLocal || v.Scope == parser.ScopeArguments:
			own[v.FuncStart] = true
		}
	}

	slices.SortStableFunc(found, func(a, b *parser.VarDef) int { return cmp.Compare(a.Line, b.Line) })

	var lines parser.LineTable

	for _, v := range found {
		// `i = i + 1` after `var i` sets the function's own, though it is
		// recorded as a variables one: that takes the scope written out.
		if scope == parser.ScopeVariables && v.FuncStart >= 0 && own[v.FuncStart] {
			if lines == nil {
				lines = parser.NewLineTable(content)
			}

			text, _ := lines.Line(content, int(v.Line))
			if at, _ := scopedNameAt(text, v); at < 0 {
				continue
			}
		}

		return v
	}

	return nil
}

// scopedNameAt is where v's name starts in text, the line that declares it,
// written with its scope: `variables.dao`. -1 where it is not.
func scopedNameAt(text string, v *parser.VarDef) (start, end int) {
	written := parser.ScopeName(v.Scope) + "." + v.Name

	for at := 0; at+len(written) <= len(text); at++ {
		end = at + len(written)
		if strings.EqualFold(text[at:end], written) && (end == len(text) || !lex.IsIdent(text[end])) &&
			(at == 0 || !lex.IsIdent(text[at-1]) && text[at-1] != '.') {
			return end - len(v.Name), end
		}
	}

	return -1, -1
}

// bestVarDeclPerScope returns the declaration in force at line for each scope in
// order, indexed the same way as order.
func bestVarDeclPerScope(vars []parser.VarDef, name string, order []parser.Scope, line int) []*parser.VarDef {
	if name == "" {
		return make([]*parser.VarDef, len(order))
	}

	inFunc := make([]*parser.VarDef, len(order))
	atFile := make([]*parser.VarDef, len(order))

	// Scope values are small and dense, so a lookup from scope to its position in
	// the order beats searching the order per declaration.
	slot := [64]int{}
	for i := range slot {
		slot[i] = -1
	}

	for i, sc := range order {
		if int(sc) < len(slot) {
			slot[sc] = i
		}
	}

	// The name is checked before the scope, and cheaply before that.
	//
	// A single-scope walk rejects on the scope first, which is very selective and
	// leaves EqualFold running on a handful of declarations. This walk admits
	// every scope, so without a cheap guard EqualFold runs on all of them — and a
	// function call per declaration is what made the one pass cost more than the
	// nine it replaced. Length and a folded first byte reject almost everything
	// inline.
	want := lex.LowerASCII(name[0])

	for i := range vars {
		v := &vars[i]

		if len(v.Name) != len(name) || lex.LowerASCII(v.Name[0]) != want {
			continue
		}

		if int(v.Scope) >= len(slot) {
			continue
		}

		at := slot[v.Scope]
		if at < 0 || !strings.EqualFold(v.Name, name) {
			continue
		}

		enclosing := v.FuncStart >= 0 && line >= v.FuncStart && line <= v.FuncEnd

		switch {
		case enclosing:
			inFunc[at] = nearerTo(inFunc[at], v, line)
		case v.FuncStart < 0:
			atFile[at] = nearerTo(atFile[at], v, line)
		}
	}

	// A declaration inside the enclosing function outranks one outside it, per
	// scope, which is what bestVarDecl did one scope at a time.
	for i := range inFunc {
		if inFunc[i] == nil {
			inFunc[i] = atFile[i]
		}
	}

	return inFunc
}

// bestVarDecl picks the declaration of name in the given scope that is actually
// in scope at the cursor.
//
// Used for a scope-qualified name, where there is only one scope to consider.
// An unscoped name goes through bestVarDeclPerScope, which answers for all nine
// in one pass; this states the rule plainly for one, and is what that version is
// checked against.
//
// A declaration inside the enclosing function wins over one outside it, because
// that is what the name means there. Among several, the nearest at or before the
// cursor wins, so a variable reassigned down a page resolves to the assignment
// in force rather than to whichever the parser recorded first — the same rule
// CanResolveCall uses for component refs, and for the same reason.
func bestVarDecl(vars []parser.VarDef, name string, scope parser.Scope, line int) *parser.VarDef {
	var (
		inFunc *parser.VarDef
		atFile *parser.VarDef
	)

	for i := range vars {
		v := &vars[i]
		if v.Scope != scope || !strings.EqualFold(v.Name, name) {
			continue
		}

		enclosing := v.FuncStart >= 0 && line >= v.FuncStart && line <= v.FuncEnd

		switch {
		case enclosing:
			inFunc = nearerTo(inFunc, v, line)
		case v.FuncStart < 0:
			atFile = nearerTo(atFile, v, line)
		}
	}

	if inFunc != nil {
		return inFunc
	}

	return atFile
}

// nearerTo keeps whichever declaration is the one in force at line: the latest
// at or before it, or failing that the earliest after it, so a forward reference
// still lands somewhere rather than nowhere.
func nearerTo(current, candidate *parser.VarDef, line int) *parser.VarDef {
	if current == nil {
		return candidate
	}

	curBefore := int(current.Line) <= line
	candBefore := int(candidate.Line) <= line

	switch {
	case curBefore && candBefore:
		if candidate.Line > current.Line {
			return candidate
		}
	case !curBefore && !candBefore:
		if candidate.Line < current.Line {
			return candidate
		}
	case candBefore:
		return candidate
	}

	return current
}

// crossFileVarDef looks for a shared-scope declaration in the files that
// conventionally hold them.
//
// Only reached when the current file does not declare the name, and only for the
// four shared scopes, so an ordinary variable lookup never reads another file.
// Application.cfc is found by walking up from the document, which is how the
// engine finds it; Server.cfc has no such rule, so the workspace roots are the
// only place to look.
func (s *Server) crossFileVarDef(scope parser.Scope, word string, docURI uri.URI) []protocol.Location {
	names, ok := crossFileScopes[scope]
	if !ok {
		return nil
	}

	// Through the open buffers: Application.cfc is often the file being
	// edited, and a line read from the saved copy lands the cursor wherever
	// the declaration used to be.
	fsys := s.refsFS()

	for _, dir := range s.varSearchDirs(docURI, scope) {
		for _, name := range names {
			path := filepath.Join(dir, name)

			content, err := vfs.ReadString(fsys, path)
			if err != nil {
				continue
			}

			targetURI := cfpath.ToURI(path)

			// Line -1: nothing in the target file encloses the cursor, so every
			// declaration there is file-level as far as this search is concerned.
			if best := bestVarDeclAnywhere(parser.ParseVars(content), word, scope); best != nil {
				if loc := varLocation(targetURI, content, *best, word); loc != nil {
					return []protocol.Location{*loc}
				}
			}
		}
	}

	return nil
}

// bestVarDeclAnywhere is bestVarDecl for another file, where "the enclosing
// function" means nothing — an application variable is set inside
// onApplicationStart, and the reader is not in it.
func bestVarDeclAnywhere(vars []parser.VarDef, name string, scope parser.Scope) *parser.VarDef {
	for i := range vars {
		if vars[i].Scope == scope && strings.EqualFold(vars[i].Name, name) {
			return &vars[i]
		}
	}

	return nil
}

// varSearchDirs is where to look for the file a shared scope is declared in,
// nearest first.
func (s *Server) varSearchDirs(docURI uri.URI, scope parser.Scope) []string {
	baseDir := filepath.Dir(fileuri.Path(docURI))

	var dirs []string

	// Application.cfc governs from the directory it sits in downwards, so the
	// walk up from the document is the right search and the resolver already
	// caches it.
	if scope != parser.ScopeServer {
		if appDir := s.getResolver().FindApplicationRoot(baseDir); appDir != "" {
			dirs = append(dirs, appDir)
		}
	}

	return append(dirs, s.searchRoots()...)
}

// varLocation points at the identifier on its declaring line rather than at the
// line, so the editor reveals the name.
//
// One line, not all of them. This used to split the whole document into a
// []string to read a single row of it: a megabyte allocated per lookup on a
// 64,000-line component, and the only thing wanted from it was one line's text.
func varLocation(docURI uri.URI, content string, v parser.VarDef, name string) *protocol.Location {
	if v.NameStart > 0 && v.NameStart+len(v.Name) <= len(content) {
		lineStart := strings.LastIndexByte(content[:v.NameStart], '\n') + 1
		col := utf16Len(content[lineStart:v.NameStart])

		// Not v.Line, the tag's: its name="…" can be on a later one.
		line := conv.Uint32(strings.Count(content[:lineStart], "\n"))

		return &protocol.Location{URI: docURI, Range: protocol.Range{
			Start: protocol.Position{Line: line, Character: col},
			End:   protocol.Position{Line: line, Character: col + utf16Len(v.Name)},
		}}
	}

	text := parser.LineTextAt(content, int(v.Line))

	// Not the argument of `function setDao( dao ) { variables.dao = dao; }`.
	if start, end := scopedNameAt(text, &v); start >= 0 {
		return &protocol.Location{URI: docURI, Range: protocol.Range{
			Start: protocol.Position{Line: v.Line, Character: utf16Len(text[:start])},
			End:   protocol.Position{Line: v.Line, Character: utf16Len(text[:end])},
		}}
	}

	rng, _ := rangeInLine(text, v.Line, name)

	return &protocol.Location{URI: docURI, Range: rng}
}

// documentVars returns the declarations in an open document, through the cached
// parse result when there is one. A definition request on a file the server has
// not parsed is rare but not impossible, and re-parsing beats declining.
func (s *Server) documentVars(docURI uri.URI, content string) []parser.VarDef {
	return withProperties(s.documentParse(docURI, content), content)
}

// documentParse is the parse documentVars reads.
func (s *Server) documentParse(docURI uri.URI, content string) *parser.ParseResult {
	s.mu.RLock()
	pr := s.parseResults[docURI]
	s.mu.RUnlock()

	if pr != nil && pr.Content == content {
		return pr
	}

	return parser.ParseWithOptions("", content, &parser.ParseOptions{Shallow: true, KeepVars: true})
}

// isCallAt reports whether the word at the cursor is immediately followed by an
// opening paren, which makes it a call rather than a variable. Without this the
// variable branch would claim every function name that happens to share a name
// with a local.
func isCallAt(content string, line, char int) bool {
	text := parser.LineTextAt(content, line)
	if text == "" {
		return false
	}

	end := min(char, len(text))
	for end < len(text) && parser.IsWordChar(text[end]) {
		end++
	}

	for end < len(text) && (text[end] == ' ' || text[end] == '\t') {
		end++
	}

	return end < len(text) && text[end] == '('
}

// namesArgument reports whether the word at line and char is given a value,
// `title=1`, as an assignment and a call's named argument both are written.
func namesArgument(content string, line, char int) bool {
	text := parser.LineTextAt(content, line)

	end := min(char, len(text))
	for end < len(text) && parser.IsWordChar(text[end]) {
		end++
	}

	rest := strings.TrimLeft(text[end:], " \t")

	return strings.HasPrefix(rest, "=") && !strings.HasPrefix(rest, "==") && !strings.HasPrefix(rest, "=>")
}

// isVariableUse reports whether the word at line and char is a use of a
// variable the document declares, as references counts them.
func (s *Server) isVariableUse(content string, line, char int, word string, docURI uri.URI) bool {
	q, ok := s.newVarQuery(word, content, docURI, parser.NewLineTable(content), line, char)
	if !ok {
		return false
	}

	occs, _ := q.occurrences(false, 0)
	if occs == nil {
		occs, _ = q.occurrences(true, parser.ScopeArguments)
	}

	return occs != nil
}
