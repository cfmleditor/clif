// The completion cache: snippet policy, what a document's cache holds and how it is rebuilt.

package server

import (
	"slices"
	"strings"
	"time"

	"github.com/cfmleditor/clif/internal/lex"
	cflog "github.com/cfmleditor/clif/internal/log"
	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/resolve"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// snippetPolicy is which completions keep their snippet, `save( ${1:user} )`,
// and which insert their name alone.
type snippetPolicy struct {
	tags, functions bool
	// plain is a client that takes no snippets at all.
	plain bool
	// hoisted is a list whose items are snippets unless they say otherwise.
	hoisted bool
}

// beforeWritten turns off the snippet of what the text after the cursor has
// already: a function's before its `(`, where accepting `getUser` gave
// `getUser()( id )`, and a tag's before its attributes or its `>`, where
// `<cfset` gave `<cfset> x = 1>`.
func (p *snippetPolicy) beforeWritten(content string, line, char int, tag bool) {
	if isCallAt(content, line, char) {
		p.functions = false
	}

	if !tag {
		return
	}

	at := cursorOffset(content, line, char)
	for at < len(content) && lex.IsWord(content[at]) {
		at++
	}

	rest := content[at:]
	written, _, _ := strings.Cut(rest, "\n")

	if i := strings.IndexAny(written, "<>"); i >= 0 && written[i] == '>' {
		p.tags = false

		return
	}

	// `<cfset rows = {`, `<cfset save(` or an attribute, which may be on the line after.
	name := lex.SkipSpace(rest, 0)

	end := name
	for end < len(rest) && (lex.IsWord(rest[end]) || rest[end] == '.') {
		end++
	}

	if next := lex.SkipSpace(rest, end); end > name && next < len(rest) && (rest[next] == '=' || rest[next] == '(') {
		p.tags = false
	}
}

// apply blanks the snippets p turns off, copying only if it has something to
// change: items is frequently a slice the server handed over rather than
// copied, the process-wide list of built-ins or a document's cache entry, and
// writing over it rewrote it for every session of the process.
func (p *snippetPolicy) apply(items []protocol.CompletionItem) []protocol.CompletionItem {
	if p.tags && p.functions && !p.plain {
		return items
	}

	var out []protocol.CompletionItem

	for i := range items {
		it := &items[i]
		if it.InsertTextFormat != protocol.InsertTextFormatSnippet && (!p.hoisted || it.InsertTextFormat != 0) {
			continue
		}

		isTag := it.Kind == protocol.CompletionItemKindKeyword
		isFunc := it.Kind == protocol.CompletionItemKindFunction || it.Kind == protocol.CompletionItemKindMethod

		nameOnly := isTag && !p.tags || isFunc && !p.functions
		if !nameOnly && !p.plain {
			continue
		}

		if out == nil {
			out = slices.Clone(items)
		}

		out[i].InsertTextFormat = protocol.InsertTextFormatPlainText

		edit, hasEdit := it.TextEdit.(*protocol.TextEdit)

		switch {
		case hasEdit:
			out[i].TextEdit = &protocol.TextEdit{Range: edit.Range, NewText: plainSnippet(edit.NewText)}
		case isTag || isFunc:
			out[i].InsertText = protocol.Optional[string]{}
		default:
			if text, ok := it.InsertText.Get(); ok {
				out[i].InsertText = optStr(plainSnippet(text))
			}
		}
	}

	if out == nil {
		return items
	}

	return out
}

// plainSnippet is a snippet as the text it starts as: its stops gone, its
// placeholders what they show, its escapes undone.
func plainSnippet(snippet string) string {
	var b strings.Builder

	depth := 0

	for i := 0; i < len(snippet); i++ {
		c := snippet[i]

		switch {
		case c == '\\' && i+1 < len(snippet) && strings.IndexByte(`\$}`, snippet[i+1]) >= 0:
			i++
			b.WriteByte(snippet[i])
		case c == '$' && i+1 < len(snippet) && isDigit(snippet[i+1]):
			for i+1 < len(snippet) && isDigit(snippet[i+1]) {
				i++
			}
		case c == '$' && i+2 < len(snippet) && snippet[i+1] == '{' && isDigit(snippet[i+2]):
			i += 2
			for i+1 < len(snippet) && isDigit(snippet[i+1]) {
				i++
			}

			if i+1 < len(snippet) && snippet[i+1] == ':' {
				i++
			}

			depth++
		case c == '}' && depth > 0:
			depth--
		default:
			b.WriteByte(c)
		}
	}

	return b.String()
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// inheritedCached is a document's inherited functions and what they were read
// from. The index is not all of it: a file that changes on disk is indexed
// first and the resolver's paths dropped after, so an answer between the two
// has the new index's generation and the old paths' component, or none.
type inheritedCached struct {
	from  inheritedFrom
	items []protocol.CompletionItem
}

type inheritedFrom struct {
	gen      uint64
	resolver *resolve.Resolver
	paths    uint64
}

// completionFromCache returns the items for the cursor's scope: the static
// builtins, the file's cached own items (globals and functions), the inherited
// functions (cached per index generation), and the enclosing function's local
// variables.
func (s *Server) completionFromCache(docURI uri.URI, line int) []protocol.CompletionItem {
	builtins := s.builtinFuncItems()
	fileItems := s.compCache.GetFile(docURI)

	funcItems := s.funcNameItems(docURI, line)
	funcItems = append(funcItems, s.writtenItems(docURI, line, fileItems)...)
	inherited := s.inheritedFuncItemsCached(docURI)

	if len(fileItems) == 0 && len(funcItems) == 0 && len(inherited) == 0 {
		return builtins
	}

	items := make([]protocol.CompletionItem, 0, len(builtins)+len(fileItems)+len(inherited)+len(funcItems))
	items = append(items, builtins...)
	items = append(items, fileItems...)

	if len(inherited) > 0 {
		builtinLabels := getBuiltinFuncLabels()

		var fileLabels map[string]struct{}
		if len(fileItems) > 0 {
			fileLabels = make(map[string]struct{}, len(fileItems))
			for i := range fileItems {
				fileLabels[strings.ToLower(fileItems[i].Label)] = struct{}{}
			}
		}

		for i := range inherited {
			low := strings.ToLower(inherited[i].Label)
			if _, ok := builtinLabels[low]; ok {
				continue
			}

			if _, ok := fileLabels[low]; ok {
				continue
			}

			items = append(items, inherited[i])
		}
	}

	return append(items, funcItems...)
}

// inheritedFuncItemsCached returns inherited functions for docURI, caching the
// resolved slice by the state it was read from (inheritedFrom) so keystrokes inside a file
// do not repeatedly walk its inheritance chain.
func (s *Server) inheritedFuncItemsCached(docURI uri.URI) []protocol.CompletionItem {
	// Read before the answer is: a change during it leaves the entry behind.
	r := s.getResolver()
	from := inheritedFrom{gen: s.index.Generation(), resolver: r, paths: r.PathEpoch()}

	s.mu.RLock()
	cached, ok := s.inheritedCache[docURI]
	s.mu.RUnlock()

	if ok && cached.from == from {
		return cached.items
	}

	items := s.inheritedFuncItems(docURI)

	s.mu.Lock()
	if _, open := s.documents[docURI]; open {
		if s.inheritedCache == nil {
			s.inheritedCache = make(map[uri.URI]inheritedCached)
		}

		s.inheritedCache[docURI] = inheritedCached{from: from, items: items}
	}
	s.mu.Unlock()

	return items
}

// inheritedFuncItems is the functions of the components docURI extends, which
// it calls by their bare names.
func (s *Server) inheritedFuncItems(docURI uri.URI) []protocol.CompletionItem {
	items := slices.DeleteFunc(s.memberItemsOf(s.basesOf(docURI), memberItems{snippets: true, private: true}), func(it protocol.CompletionItem) bool {
		return it.Kind != protocol.CompletionItemKindMethod
	})

	for i := range items {
		items[i].Kind = protocol.CompletionItemKindFunction
	}

	return items
}

// funcNameItems is what the function around line calls its own by a bare name:
// its arguments and its local variables.
func (s *Server) funcNameItems(docURI uri.URI, line int) []protocol.CompletionItem {
	args := s.scopeArgumentsCompletion(docURI, line)
	for i := range args {
		args[i].SortText = optStr(SortLocalVariables + args[i].Label)
	}

	return appendNewItems(args, s.localVarItems(docURI, line))
}

// writtenItems is the names the function around line writes with no scope and
// no declaration, but those of have.
func (s *Server) writtenItems(docURI uri.URI, line int, have []protocol.CompletionItem) []protocol.CompletionItem {
	scope, pr := s.funcScopeAt(docURI, line)
	if scope.Start < 0 {
		return nil
	}

	undeclared := pr.UndeclaredFuncVars(scope)
	if len(undeclared) == 0 {
		return nil
	}

	var haveSet map[string]struct{}
	if len(have) > 0 {
		haveSet = make(map[string]struct{}, len(have))
		for i := range have {
			haveSet[strings.ToLower(have[i].Label)] = struct{}{}
		}
	}

	var items []protocol.CompletionItem

	for _, v := range undeclared {
		if _, exists := haveSet[strings.ToLower(v)]; !exists {
			items = append(items, protocol.CompletionItem{Label: v, Kind: protocol.CompletionItemKindVariable, SortText: optStr(SortLocalVariables + v)})
		}
	}

	return items
}

// localScopeItems is what follows `local.` on line: the function's variables
// without its arguments, which are not in that scope.
func (s *Server) localScopeItems(docURI uri.URI, line int) []protocol.CompletionItem {
	args := s.scopeArgumentsCompletion(docURI, line)

	return slices.DeleteFunc(s.localVarItems(docURI, line), func(v protocol.CompletionItem) bool {
		return slices.ContainsFunc(args, func(a protocol.CompletionItem) bool { return strings.EqualFold(a.Label, v.Label) })
	})
}

// funcScopeAt is the function line is in, starting at -1 when it is in none, and
// the document's parse. The parse moves its functions with every edit; a copy of
// their lines the server kept beside it did not when a line was added inside
// one, and every function below was then looked for where it had been.
//
// The caller holds the document's lock.
func (s *Server) funcScopeAt(docURI uri.URI, line int) (parser.FuncScope, *parser.ParseResult) {
	s.mu.RLock()
	pr := s.parseResults[docURI]
	s.mu.RUnlock()

	if pr == nil {
		return parser.FuncScope{Start: -1, End: -1}, nil
	}

	scope := pr.FuncScopeAt(line)

	return scope, pr
}

// localVarItems is the variables the function around line declares, but those
// of its callbacks that line is not in. They are
// read from the parse, which follows every edit and reads one function again:
// kept in the cache instead, and put there a while after an edit in the
// function, they were missing until it had been edited.
//
// The caller holds the document's lock.
func (s *Server) localVarItems(docURI uri.URI, line int) []protocol.CompletionItem {
	scope, pr := s.funcScopeAt(docURI, line)
	if scope.Start < 0 {
		return nil
	}

	vars := pr.VisibleFuncVars(scope, line)
	items := make([]protocol.CompletionItem, 0, len(vars))
	seen := make(map[string]bool, len(vars))

	for _, v := range vars {
		// CFML's names have no case: `logBox` and `logbox` are one.
		low := strings.ToLower(v)
		if seen[low] {
			continue
		}

		seen[low] = true

		items = append(items, protocol.CompletionItem{Label: v, Kind: protocol.CompletionItemKindVariable, SortText: optStr(SortLocalVariables + v)})
	}

	return items
}

// rebuildFileCompletionCache rebuilds the file-level completion cache (builtins + globals).
// Called on didOpen and didSave. Builtins are included here since this only runs
// on open/save, avoiding per-request copies.
func (s *Server) rebuildFileCompletionCache(docURI uri.URI) {
	defer s.lockDoc(docURI)()

	s.mu.RLock()
	pr := s.parseResults[docURI]
	s.mu.RUnlock()

	if pr != nil {
		s.rebuildFileCompletionCacheFromPR(docURI, pr)

		return
	}

	content, ok := s.getDocument(docURI)
	if !ok {
		return
	}

	newPR := s.parseContent(docURI, content)
	s.mu.Lock()
	s.parseResults[docURI] = newPR
	s.mu.Unlock()
	s.rebuildFileCompletionCacheFromPR(docURI, newPR)
}

// rebuildFileCompletionCacheFromPR rebuilds file-level completion from an existing ParseResult.
//
// The caller must hold the document's lock: what pr.WrittenVars reads
// memoises in place. It is not taken here because rebuildFileCompletionCache
// already holds it by the time it calls this, and lockDoc hands out plain
// sync.Mutexes — taking it twice on one goroutine deadlocks rather than
// nesting.
func (s *Server) rebuildFileCompletionCacheFromPR(docURI uri.URI, pr *parser.ParseResult) {
	start := time.Now()

	globals, thisVarNames, sum := pr.WrittenVars()

	s.mu.Lock()
	if s.parseResults[docURI] != pr { // closed or superseded by a newer parse
		s.mu.Unlock()

		return
	}

	s.writtenSums[docURI] = sum
	s.mu.Unlock()

	items := make([]protocol.CompletionItem, 0, len(globals)+len(thisVarNames)+len(pr.Funcs))
	varPrefix := s.scopePrefix("variables")
	thisPrefix := s.scopePrefix("this")

	items = appendScopedVars(items, globals, varPrefix, protocol.CompletionItemKindVariable)
	items = appendScopedVars(items, thisVarNames, thisPrefix, protocol.CompletionItemKindProperty)

	for j := range pr.Funcs {
		f := &pr.Funcs[j]

		var detail strings.Builder
		detail.WriteString(f.Name)
		detail.WriteByte('(')

		writeArgDetail(&detail, f.Arguments)
		insertText := callSnippet(f.Name, requiredArgs(f.Arguments))
		items = append(items, protocol.CompletionItem{
			Label:  f.Name,
			Kind:   protocol.CompletionItemKindFunction,
			Detail: optStr(detail.String()),

			InsertText: optStr(insertText),

			InsertTextFormat: protocol.InsertTextFormatSnippet,
			SortText:         optStr(SortUserFunctions + f.Name),
		})
	}

	s.compCache.PutFile(docURI, items)

	varsItems := make([]protocol.CompletionItem, 0, len(globals))
	for _, v := range globals {
		varsItems = append(varsItems, protocol.CompletionItem{Label: v, Kind: protocol.CompletionItemKindVariable, SortText: optStr(SortLocalVariables + v)})
	}

	thisItems := make([]protocol.CompletionItem, 0, len(pr.Funcs))
	for _, v := range thisVarNames {
		thisItems = append(thisItems, protocol.CompletionItem{Label: v, Kind: protocol.CompletionItemKindProperty, SortText: optStr(SortLocalVariables + v)})
	}

	// The variables scope holds the functions too, private ones included.
	methods := make([]protocol.CompletionItem, 0, len(pr.Funcs))

	for j := range pr.Funcs {
		f := &pr.Funcs[j]

		var detail strings.Builder
		detail.WriteString(f.Name)
		detail.WriteByte('(')

		for i := range f.Arguments {
			arg := &f.Arguments[i]
			if i > 0 {
				detail.WriteString(", ")
			}

			if arg.Type != "" {
				detail.WriteString(arg.Type)
				detail.WriteByte(' ')
			}

			detail.WriteString(arg.Name)
		}

		detail.WriteString(")")
		methods = append(methods, protocol.CompletionItem{
			Label:  f.Name,
			Kind:   protocol.CompletionItemKindMethod,
			Detail: optStr(detail.String()),

			SortText: optStr(SortUserFunctions + f.Name),
		})
	}

	s.compCache.PutFunc(docURI, "__variables__", appendNewItems(varsItems, methods))
	s.compCache.PutFunc(docURI, "__this__", append(thisItems, methods...))
	s.log.Debug("completion: file globals rebuilt",
		cflog.String("uri", string(docURI)),
		cflog.Int("globals", len(globals)),
		cflog.Duration("dur", time.Since(start)),
	)
}
