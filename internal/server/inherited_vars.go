package server

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/frameworkapi"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/vfs"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// A component's variables scope is one with those of the components it
// extends: what a base's init() sets, and its properties, are read by name in
// every function of the ones below.

// baseFile is a component that an open one extends, with its declarations.
type baseFile struct {
	uri     uri.URI
	content string
	pr      *parser.ParseResult
	vars    []parser.VarDef
}

// maxBaseFiles bounds the parses kept: a few components are extended by all.
const maxBaseFiles = 32

// baseFiles are the components docURI extends, nearest first, that can be
// read. Completion asks at each `variables.`, so a file's parse is kept until
// its text changes.
func (s *Server) baseFiles(docURI uri.URI) []*baseFile {
	var (
		out  []*baseFile
		fsys = s.refsFS()
	)

	for _, path := range s.basesOf(docURI) {
		// A bundled framework's outline has no declarations to go to.
		if frameworkapi.IsStub(path) {
			continue
		}

		content, err := vfs.ReadString(fsys, path)
		if err != nil || cfpath.IsBinary(content) {
			continue
		}

		s.mu.RLock()
		base := s.baseParses[path]
		s.mu.RUnlock()

		if base == nil || base.content != content {
			pr := parser.ParseWithOptions(cfpath.ToURI(path), content, &parser.ParseOptions{Shallow: true, KeepVars: true})
			base = &baseFile{uri: cfpath.ToURI(path), content: content, pr: pr, vars: withProperties(pr, content)}

			s.mu.Lock()

			if s.baseParses == nil || len(s.baseParses) >= maxBaseFiles {
				s.baseParses = map[string]*baseFile{}
			}

			s.baseParses[path] = base
			s.mu.Unlock()
		}

		out = append(out, base)
	}

	return out
}

// withProperties is the declarations of pr, a parse of content, those of the
// variables its tags fill (<cfquery name="rs">), and its properties, which are variables of the component: `property name="dao"` is
// what variables.dao is declared by.
func withProperties(pr *parser.ParseResult, content string) []parser.VarDef {
	vars, properties := pr.AllVars(), pr.PropertySymbols()
	if filled := pr.FilledVars(content); len(filled) > 0 {
		vars = append(slices.Clip(vars), filled...)
	}

	if len(properties) == 0 {
		return vars
	}

	vars = slices.Clip(vars)

	var lines parser.LineTable
	if pr.Content == content {
		lines = pr.LineTable()
	} else {
		lines = parser.NewLineTable(content)
	}

	for i := range properties {
		p := &properties[i]

		start, ok := lines.Start(int(p.NameLine))
		if !ok {
			continue
		}

		text, _ := lines.Line(content, int(p.NameLine))
		start += lineByteCol(text, p.NameCol)

		if end := start + len(p.Name); end <= len(content) && strings.EqualFold(content[start:end], p.Name) {
			vars = append(vars, parser.VarDef{
				Name: p.Name, Scope: parser.ScopeVariables, Line: p.NameLine, NameStart: start, FuncStart: -1, FuncEnd: -1,
			})
		}
	}

	return vars
}

// inheritedScope is the scope a variable read through scope, or bare, may have
// from a component below in the chain, and whether it may have one.
func inheritedScope(scoped bool, scope parser.Scope) (parser.Scope, bool) {
	if !scoped {
		return parser.ScopeVariables, true
	}

	return scope, scope == parser.ScopeVariables || scope == parser.ScopeThis
}

// inheritedVarDef is where the nearest component docURI extends declares word.
func (s *Server) inheritedVarDef(docURI uri.URI, word string, scoped bool, scope parser.Scope) *protocol.Location {
	scope, ok := inheritedScope(scoped, scope)
	if !ok {
		return nil
	}

	for _, base := range s.baseFiles(docURI) {
		if best := varDeclElsewhere(base.vars, word, scope, base.content); best != nil {
			return varLocation(base.uri, base.content, *best, word)
		}
	}

	return nil
}

// fileUses is where a variable is named in one file.
type fileUses struct {
	uri     uri.URI
	content string
	uses    []parser.VarOccurrence
}

// inheritedUses are the uses, in q's document and in the components it extends,
// of the variable under the cursor, which one of them declares and the
// document does not. nil when none does.
func (s *Server) inheritedUses(docURI uri.URI, q *varQuery, scoped bool, scope parser.Scope) []fileUses {
	scope, ok := inheritedScope(scoped, scope)
	if !ok {
		return nil
	}

	bases := s.baseFiles(docURI)

	last := -1

	for i, base := range bases {
		if varDeclElsewhere(base.vars, q.word, scope, base.content) != nil {
			last = i // the ones below it may set it too
		}
	}

	if last < 0 {
		return nil
	}

	uses := q.underCursor(parser.FindVariableOccurrences(q.content, q.word, scope, nil, q.spans, functionsShadowingVar(q.vars, q.content, q.spans, q.lines, q.word), false))
	if uses == nil {
		return nil
	}

	out := []fileUses{{uri: docURI, content: q.content, uses: uses}}

	for _, base := range bases[:last+1] {
		lines := parser.NewLineTable(base.content)
		spans := parser.FunctionSpansOf(cfpath.FromURI(string(base.uri)), base.content)

		uses := parser.FindVariableOccurrences(base.content, q.word, scope, nil, spans, functionsShadowingVar(base.vars, base.content, spans, lines, q.word), false)
		out = append(out, fileUses{uri: base.uri, content: base.content, uses: withPropertyUse(base.vars, q.word, scope, base.content, uses)})
	}

	return out
}

// withPropertyUse is uses with the name in the property that declares the
// variable, which is in a string and no use of its own.
func withPropertyUse(vars []parser.VarDef, name string, scope parser.Scope, content string, uses []parser.VarOccurrence) []parser.VarOccurrence {
	if scope != parser.ScopeVariables {
		return uses
	}

	for i := range vars {
		v := &vars[i]
		if v.Scope != scope || v.FuncStart >= 0 || v.NameStart <= 0 || !strings.EqualFold(v.Name, name) {
			continue
		}

		at, found := slices.BinarySearchFunc(uses, v.NameStart, func(o parser.VarOccurrence, start int) int { return o.Start - start })
		if !found && v.NameStart+len(v.Name) <= len(content) {
			uses = slices.Insert(uses, at, parser.VarOccurrence{Start: v.NameStart, End: v.NameStart + len(v.Name)})
		}
	}

	return uses
}

// inheritedVariableItems are the variables the components docURI extends
// declare, for completion after `variables.`.
func (s *Server) inheritedVariableItems(docURI uri.URI) []protocol.CompletionItem {
	var items []protocol.CompletionItem

	for _, base := range s.baseFiles(docURI) {
		var found []protocol.CompletionItem

		for _, name := range base.pr.VariablesVars() {
			found = append(found, protocol.CompletionItem{
				Label: name, Kind: protocol.CompletionItemKindVariable, SortText: optStr(SortLocalVariables + name),
			})
		}

		items = appendNewItems(items, found)
	}

	return items
}
