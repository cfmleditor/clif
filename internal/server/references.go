package server

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/docs"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/lex"
	cflog "github.com/cfmleditor/clif/internal/log"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/refs"
	"github.com/cfmleditor/clif/internal/vfs"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// handleReferences answers textDocument/references.
//
// Opt-in: it is off unless `"references": {"enabled": true}` is set, and the
// capability is advertised only when it is on, so a client that has not opted
// in never offers the command and never sends the request. What is being tried
// out behind the flag is the cost — answering one request walks and parses
// every CFML file under the search roots, the same scan `clif.findRefs`
// and the `refs` CLI do, and how that feels on a large workspace is the open
// question.
//
// Two kinds of thing can be under the cursor and they are searched differently:
// a component dot-path (`new models.UserDAO()`, an `extends`, a `<cfinvoke
// component>`) is matched against parsed component refs, and anything else is
// treated as a function name and matched against parsed call sites.
func (s *Server) handleReferences(ctx context.Context, rawParams []byte) (any, error) {
	// Defensive: a client that sends the request anyway gets an empty answer
	// rather than a workspace scan it was never offered.
	if !s.References {
		return nil, nil
	}

	var params protocol.ReferenceParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, err
	}

	docURI := params.TextDocument.URI

	unlock := s.lockDoc(docURI)

	var releaseOnce sync.Once

	release := func() { releaseOnce.Do(unlock) }
	defer release()

	content, ok := s.getDocument(docURI)
	if !ok {
		return nil, nil
	}

	var (
		line  = int(params.Position.Line)
		char  = byteCol(content, line, params.Position.Character)
		start = time.Now()
	)

	if comp := s.componentPathAt(content, line, char, docURI); comp != "" {
		release()

		locs := s.componentReferences(ctx, comp, filepath.Dir(cfpath.FromURI(string(docURI))))
		s.log.Debug("references: component", cflog.String("component", comp), cflog.Int("results", len(locs)), cflog.Any("dur", time.Since(start)))

		return locs, nil
	}

	// A property DI/1 injects is a variable, whose uses these are not.
	if n, file := s.injectedAt(content, line, char, docURI); file != "" && n.Kind != parser.NameProperty {
		release()

		return s.componentFileReferences(ctx, componentBase(file), file), nil
	}

	if layout := s.layoutAt(content, line, char, docURI); layout != "" {
		release()

		return s.layoutReferences(ctx, layout), nil
	}

	if def, _, _ := s.routedFuncAt(cfpath.FromURI(string(docURI)), content, line, char); def != nil {
		release()

		return s.findFunctionReferences(ctx, def.Name, docURI, defLocation(def), params.Context.IncludeDeclaration), nil
	}

	word := parser.WordAtPosition(content, line, char)
	if word == "" {
		return nil, nil
	}

	if plan, ok := s.prepareArgumentReferences(word, content, docURI, line, char, params.Context.IncludeDeclaration); ok {
		// `this.save = function() {}` sets a variable and declares a method.
		var methodDecl *protocol.Location

		isMethod := s.isMethodVariable(word, content, docURI, line, char)
		if isMethod {
			methodDecl = s.declarationOf(word, content, docURI, line, char)
		}

		release()

		locs := s.finishArgumentReferences(ctx, plan)
		if isMethod {
			calls := s.findFunctionReferences(ctx, word, docURI, methodDecl, false)
			locs = dedupeLocations(append(locs, calls...))
		}

		s.log.Debug("references: variable", cflog.String("word", word), cflog.Int("results", len(locs)), cflog.Any("dur", time.Since(start)))

		return locs, nil
	}

	decl := s.declarationOf(word, content, docURI, line, char)

	release()

	locs := s.findFunctionReferences(ctx, word, docURI, decl, params.Context.IncludeDeclaration)
	s.log.Debug("references: function", cflog.String("word", word), cflog.Int("results", len(locs)), cflog.Any("dur", time.Since(start)))

	return locs, nil
}

// isMethodVariable reports whether the variable at line and char is one that
// declares a method of the file, `this.save = function() {}`.
func (s *Server) isMethodVariable(word, content string, docURI uri.URI, line, char int) bool {
	def := s.index.FunctionInFile(docURI, word)
	if def == nil {
		return false
	}

	uses, _ := s.variableReferences(word, content, docURI, line, char)

	return slices.ContainsFunc(uses, func(use protocol.Location) bool { return use.Range.Start == defLocation(def).Range.Start })
}

// componentPathAt is parser.ComponentPathAtCursor, unless the cursor is on a
// variable: `add( component=handler )` and `f( contentType=kind )` read as the
// attributes a component is named in.
func (s *Server) componentPathAt(content string, line, char int, docURI uri.URI) string {
	comp := parser.ComponentPathAtCursor(content, line, char)
	if comp == "" {
		if id := s.injectedNameAt(content, line, char, docURI); id != "" {
			return id
		}

		return componentNameAt(content, line, char)
	}

	if strings.Contains(comp, ".") {
		return comp
	}

	if _, variable := s.variableReferences(comp, content, docURI, line, char); variable {
		return ""
	}

	return comp
}

// componentNameAt is the component content names at the cursor in a way that
// parser.ComponentPathAtCursor, which reads the line alone, does not know:
// `new "models.User"()`, `property name="user" cfc="User";`, `import models.User;`.
func componentNameAt(content string, line, char int) string {
	at := parser.PositionToOffset(content, line, char)
	if !mayNameComponent(content, at) {
		return ""
	}

	for _, n := range parser.ComponentNames(content) {
		if n.Start <= at && at <= n.Start+len(n.Name) {
			return n.Name
		}
	}

	return ""
}

// mayNameComponent is a quick look at what stands around the word at the
// cursor, so that hover on an ordinary call or variable does not read the
// whole text for the names in it.
func mayNameComponent(content string, at int) bool {
	inName := func(c byte) bool { return lex.IsWord(c) || c == '.' || c == '/' || c == '-' }

	start, end := at, at
	for start > 0 && inName(content[start-1]) {
		start--
	}

	for end < len(content) && inName(content[end]) {
		end++
	}

	if start == end {
		return false
	}

	before, after := strings.TrimRight(content[:start], " \t"), strings.TrimLeft(content[end:], " \t")
	if after == "" || before == "" {
		return true
	}

	switch last := before[len(before)-1]; after[0] {
	case '(': // called, unless `new` is on another line or beyond a comment
		return last == '\n' || last == '/'
	case '=', ')', ']', '}', '+', '&', '?', '<', '>', '#', '*', '|', '!':
		return false
	case ';', ',':
		return last != '=' && last != '(' && last != '#'
	default:
		return true
	}
}

// variableReferences finds every occurrence of the scoped variable binding
// under the cursor within docURI (including its declaration). It returns ok=false
// when the cursor is not on a declared variable (e.g. a function call, function
// declaration, comment, markup text, or another object's member) so
// handleReferences falls through to function references.
func (s *Server) variableReferences(word, content string, docURI uri.URI, line, char int) ([]protocol.Location, bool) {
	return s.variableReferencesWithPR(word, content, docURI, s.documentParse(docURI, content), line, char, true)
}

// variableReferencesWithPR is variableReferences using pr directly without
// touching s.parseResults[docURI], safe for cross-file snapshots where the
// caller does not hold docURI's document lock.
func (s *Server) variableReferencesWithPR(word, content string, docURI uri.URI, pr *parser.ParseResult, line, char int, includeDecl bool) ([]protocol.Location, bool) {
	qualifier := parser.QualifierBeforeWord(content, line, char)

	// A call is of a function, unless it is of a variable that holds one, which
	// FindVariableOccurrences counts among the variable's uses.
	if qualifier != "" && !strings.EqualFold(qualifier, "local") && !strings.EqualFold(qualifier, "arguments") && isCallAt(content, line, char) {
		return nil, false
	}

	scope, scoped := parser.Scope(0), false
	if qualifier != "" {
		scope, scoped = parser.ScopeForPrefix(qualifier)
		if !scoped {
			return nil, false
		}
	}

	var lines parser.LineTable
	if pr.Content == content {
		lines = pr.LineTable()
	} else {
		lines = parser.NewLineTable(content)
	}

	q, ok := s.newVarQueryFromPR(word, content, docURI, pr, lines, line, char)
	if !ok {
		return nil, false
	}

	occs, declIdx := q.occurrences(scoped, scope)
	if occs == nil && !scoped {
		// An argument's own declaration, where a local of the function has the
		// argument's name and is what a bare use of it means.
		occs, declIdx = q.occurrences(true, parser.ScopeArguments)
	}

	if occs == nil {
		if locs, ok := s.inheritedReferences(docURI, q, scoped, scope, includeDecl); ok {
			return locs, true
		}

		// One the document writes and nothing declares: `rc.total = 1`.
		writes := pr.Writes(word)
		if len(writes) == 0 {
			return nil, false
		}

		q.vars = append(slices.Clip(q.vars), writes...)
		if occs, declIdx = q.occurrences(scoped, scope); occs == nil {
			return nil, false
		}
	}

	pos := rangePositioner(content, lines)
	locs := make([]protocol.Location, 0, len(occs))

	for i, o := range occs {
		if !includeDecl && i == declIdx {
			continue
		}

		locs = append(locs, protocol.Location{
			URI:   docURI,
			Range: protocol.Range{Start: pos(o.Start), End: pos(o.End)},
		})
	}

	return locs, true
}

// inheritedReferences is variableReferences for a variable that a component
// docURI extends declares.
func (s *Server) inheritedReferences(docURI uri.URI, q *varQuery, scoped bool, scope parser.Scope, includeDecl bool) ([]protocol.Location, bool) {
	files := s.inheritedUses(docURI, q, scoped, scope)
	if files == nil {
		return nil, false
	}

	var locs []protocol.Location

	decl := s.inheritedVarDef(docURI, q.word, scoped, scope)

	for _, f := range files {
		pos := rangePositioner(f.content, parser.NewLineTable(f.content))

		for _, use := range f.uses {
			loc := protocol.Location{URI: f.uri, Range: protocol.Range{Start: pos(use.Start), End: pos(use.End)}}
			if includeDecl || decl == nil || loc != *decl {
				locs = append(locs, loc)
			}
		}
	}

	return locs, true
}

// varQuery is a variable's name in a document, and where the cursor is on it.
type varQuery struct {
	word, content string
	lines         parser.LineTable
	line, at      int
	vars          []parser.VarDef
	spans         []parser.FunctionSpan
	// function is set when a function has the name, one of the file's or a
	// built-in, which is what a call of the name is of rather than an argument.
	function bool
}

func (s *Server) newVarQuery(word, content string, docURI uri.URI, lines parser.LineTable, line, char int) (*varQuery, bool) {
	return s.newVarQueryFromPR(word, content, docURI, s.documentParse(docURI, content), lines, line, char)
}

// newVarQueryFromPR builds a varQuery from pr directly without reading
// s.parseResults[docURI], so it is safe to use on immutable text snapshots
// without holding docURI's document lock.
func (s *Server) newVarQueryFromPR(word, content string, docURI uri.URI, pr *parser.ParseResult, lines parser.LineTable, line, char int) (*varQuery, bool) {
	lineStart, ok := lines.Start(line)
	if !ok {
		return nil, false
	}

	_, function := docs.LookupFunction(word)

	var spans []parser.FunctionSpan
	if pr != nil && pr.Content == content {
		spans = pr.FunctionSpans()
	} else {
		spans = parser.FunctionSpansOf(cfpath.FromURI(string(docURI)), content)
	}

	at := lineStart + char

	return &varQuery{
		word: word, content: content, lines: lines, line: line, at: at,
		vars: visibleVars(withProperties(pr, content), content, spans, lines, at, word), spans: spans,
		function: function || s.index.FunctionInFile(docURI, word) != nil,
	}, true
}

// calledVariable is where the variable called at line and char is declared, a
// local or an argument that holds a function, `callback( item )`. ok is false
// when the word there is not called, or is not such a variable.
func (s *Server) calledVariable(content string, line, char int, docURI uri.URI) (parser.VarOccurrence, bool) {
	word := parser.WordAtPosition(content, line, char)
	if word == "" || !isCallAt(content, line, char) {
		return parser.VarOccurrence{}, false
	}

	// CFML calls its built-in whatever a variable of the name holds.
	if _, builtin := docs.LookupFunction(word); builtin {
		return parser.VarOccurrence{}, false
	}

	qualifier := parser.QualifierBeforeWord(content, line, char)

	scope, scoped := parser.ScopeForPrefix(qualifier)
	if qualifier != "" && (!scoped || scope != parser.ScopeLocal && scope != parser.ScopeArguments) {
		return parser.VarOccurrence{}, false
	}

	q, ok := s.newVarQuery(word, content, docURI, parser.NewLineTable(content), line, char)
	if !ok {
		return parser.VarOccurrence{}, false
	}

	occs, declIdx := q.occurrences(scoped, scope)
	if occs == nil {
		return parser.VarOccurrence{}, false
	}

	return occs[max(declIdx, 0)], true
}

// occurrences is every use of the variable the cursor is on, of the scope given
// when scoped, and which of them declares it, or nil when the cursor is on
// none.
func (q *varQuery) occurrences(scoped bool, scope parser.Scope) ([]parser.VarOccurrence, int) {
	// A callback's own parameter or variable, before one of the function around
	// it with the same name.
	if closure, argument, ok := closureDeclaring(q.content, q.spans, q.at, q.word); ok {
		own := parser.ScopeLocal
		if argument {
			own = parser.ScopeArguments
		}

		if !scoped || scope == own {
			return q.underCursor(parser.FindVariableOccurrences(q.content, q.word, own, &closure, q.spans, nil, argument && !q.function)), 0
		}
	}

	decl, ok := resolveVariableBinding(q.vars, q.content, q.word, q.line, scoped, scope)
	if !ok {
		return nil, -1
	}

	var (
		funcSpan    *parser.FunctionSpan
		shadowSpans []parser.FunctionSpan
	)

	if decl.Scope == parser.ScopeLocal || decl.Scope == parser.ScopeArguments {
		funcSpan = enclosingFuncSpan(q.spans, q.at)
		if funcSpan == nil && decl.FuncStart >= 0 {
			return nil, -1
		}

		if funcSpan == nil {
			// Script-page top-level `var`: skip all function bodies.
			shadowSpans = q.spans
		}
	} else {
		shadowSpans = functionsShadowingVar(q.vars, q.content, q.spans, q.lines, q.word)
	}

	occs := parser.FindVariableOccurrences(q.content, q.word, decl.Scope, funcSpan, q.spans, shadowSpans, decl.Scope == parser.ScopeArguments && !q.function)
	occs = q.underCursor(withPropertyUse(q.vars, q.word, decl.Scope, q.content, occs))

	return occs, declarationOccIndex(occs, decl, q.lines)
}

// underCursor is occs, or nil when the cursor is on none of them.
func (q *varQuery) underCursor(occs []parser.VarOccurrence) []parser.VarOccurrence {
	for _, o := range occs {
		if q.at >= o.Start && q.at <= o.End {
			return occs
		}
	}

	return nil
}

// closureDeclaring is parser.ClosureDeclaring for the function around at.
func closureDeclaring(content string, spans []parser.FunctionSpan, at int, name string) (span parser.FunctionSpan, argument, ok bool) {
	owner := enclosingFuncSpan(spans, at)
	if owner == nil {
		return parser.FunctionSpan{}, false, false
	}

	return parser.ClosureDeclaring(content, owner, at, name)
}

func resolveVariableBinding(vars []parser.VarDef, content, word string, line int, scoped bool, scope parser.Scope) (parser.VarDef, bool) {
	if scoped {
		if best := earliestVarDecl(vars, word, scope, line); best != nil {
			return *best, true
		}

		if best := varDeclElsewhere(vars, word, scope, content); best != nil {
			return *best, true
		}

		return parser.VarDef{}, false
	}

	for _, sc := range unscopedSearchOrder {
		best := earliestVarDecl(vars, word, sc, line)
		if best == nil && sc == parser.ScopeVariables {
			best = varDeclElsewhere(vars, word, sc, content)
		}

		if best != nil {
			return *best, true
		}
	}

	return parser.VarDef{}, false
}

// earliestVarDecl returns the first declaration of (name, scope) in the binding
// visible at line: inside the enclosing function if one declares it there, else
// at file scope.
func earliestVarDecl(vars []parser.VarDef, name string, scope parser.Scope, line int) *parser.VarDef {
	var inFunc, atFile *parser.VarDef

	for i := range vars {
		v := &vars[i]
		if v.Scope != scope || !strings.EqualFold(v.Name, name) {
			continue
		}

		enclosing := v.FuncStart >= 0 && line >= v.FuncStart && line <= v.FuncEnd

		switch {
		case enclosing:
			if inFunc == nil || v.Line < inFunc.Line || (v.Line == inFunc.Line && v.NameStart < inFunc.NameStart) {
				inFunc = v
			}
		case v.FuncStart < 0:
			if atFile == nil || v.Line < atFile.Line || (v.Line == atFile.Line && v.NameStart < atFile.NameStart) {
				atFile = v
			}
		}
	}

	if inFunc != nil {
		return inFunc
	}

	return atFile
}

func enclosingFuncSpan(spans []parser.FunctionSpan, at int) *parser.FunctionSpan {
	var best *parser.FunctionSpan

	for i := range spans {
		sp := &spans[i]
		if at < sp.Start || at > sp.End {
			continue
		}

		if best == nil || sp.End-sp.Start < best.End-best.Start {
			best = sp
		}
	}

	return best
}

// visibleVars is vars without the variables called name that callbacks
// declare, for a place, at, outside them: the parse files what a callback
// declares under the function around it.
func visibleVars(vars []parser.VarDef, content string, spans []parser.FunctionSpan, lines parser.LineTable, at int, name string) []parser.VarDef {
	type function struct {
		callbacks [][2]int
		own       bool // it may have a variable of the name itself
	}

	functions, some := map[int]function{}, false // by the line the function starts on

	for i := range vars {
		v := &vars[i]
		if !isOwnVar(v, name) {
			continue
		}

		if _, seen := functions[v.FuncStart]; seen {
			continue
		}

		var f function

		if owner := functionStartingOn(spans, lines, v.FuncStart); owner != nil {
			f.callbacks, f.own = parser.OtherCallbacks(content, owner, at, name)
			some = some || len(f.callbacks) > 0
		}

		functions[v.FuncStart] = f
	}

	if !some {
		return vars
	}

	inCallback := func(v *parser.VarDef, callbacks [][2]int) bool {
		return slices.ContainsFunc(callbacks, func(c [2]int) bool {
			if v.NameStart > 0 {
				return v.NameStart >= c[0] && v.NameStart <= c[1]
			}

			// A callback's parameter, of which the parse has the line.
			return v.Scope == parser.ScopeArguments && int(v.Line) >= lines.LineOf(c[0]) && int(v.Line) <= lines.LineOf(c[1])
		})
	}

	return slices.DeleteFunc(slices.Clone(vars), func(v parser.VarDef) bool {
		if !isOwnVar(&v, name) {
			return false
		}

		f := functions[v.FuncStart]

		return len(f.callbacks) > 0 && (!f.own || inCallback(&v, f.callbacks))
	})
}

// isOwnVar reports whether v is a function's own variable called name.
func isOwnVar(v *parser.VarDef, name string) bool {
	return (v.Scope == parser.ScopeLocal || v.Scope == parser.ScopeArguments) && v.FuncStart >= 0 && strings.EqualFold(v.Name, name)
}

// functionStartingOn is the one function that starts on line, or nil: two that
// start on one line cannot be told apart by it.
func functionStartingOn(spans []parser.FunctionSpan, lines parser.LineTable, line int) *parser.FunctionSpan {
	var found *parser.FunctionSpan

	for i := range spans {
		if lines.LineOf(spans[i].Start) != line {
			continue
		}

		if found != nil {
			return nil
		}

		found = &spans[i]
	}

	return found
}

// functionsShadowingVar are the functions with a variable or an argument of
// their own called name, which is what the name means all through them.
func functionsShadowingVar(vars []parser.VarDef, content string, spans []parser.FunctionSpan, lines parser.LineTable, name string) []parser.FunctionSpan {
	vars = visibleVars(vars, content, spans, lines, -1, name)

	var localStarts []int

	for j := range vars {
		v := &vars[j]
		if (v.Scope == parser.ScopeLocal || v.Scope == parser.ScopeArguments) &&
			v.FuncStart >= 0 && strings.EqualFold(v.Name, name) {
			localStarts = append(localStarts, v.FuncStart)
		}
	}

	if len(localStarts) == 0 {
		return nil
	}

	var out []parser.FunctionSpan

	for i := range spans {
		sp := &spans[i]
		startLine := lines.LineOf(sp.Start)
		endLine := lines.LineOf(sp.End)

		for _, fnStart := range localStarts {
			if fnStart >= startLine && fnStart <= endLine {
				out = append(out, *sp)

				break
			}
		}
	}

	return out
}

func declarationOccIndex(occs []parser.VarOccurrence, decl parser.VarDef, lines parser.LineTable) int {
	if decl.NameStart > 0 {
		for i, o := range occs {
			if o.Start == decl.NameStart {
				return i
			}
		}
	}

	for i, o := range occs {
		if lines.LineOf(o.Start) == int(decl.Line) {
			return i
		}
	}

	return -1
}

// openDocFS serves the editor's copy of any file it has open, falling through
// to the real filesystem for everything else.
//
// refs.Find opens files itself, from disk, and the line numbers it reports come
// from what it read. Resolving columns from the editor's buffer while the lines
// came from the saved text mixes two different versions of the file — and the
// file being edited is the likeliest one to run a reference search on.
type openDocFS struct {
	vfs.FS

	srv *Server
}

func (o openDocFS) ReadFile(path string) ([]byte, error) {
	if content, ok := o.srv.getDocument(cfpath.ToURI(path)); ok {
		return []byte(content), nil
	}

	return o.FS.ReadFile(path)
}

func (o openDocFS) ReadFileString(path string) (string, error) {
	if content, ok := o.srv.getDocument(cfpath.ToURI(path)); ok {
		return content, nil
	}

	return vfs.ReadString(o.FS, path)
}

// Walk adds to a walk the open documents not saved to disk yet: the uses in a
// new file are uses, and renaming its method without them left its own calls.
func (o openDocFS) Walk(root string, fn filepath.WalkFunc) error {
	unsaved := o.srv.unsavedFiles(root)

	if !slices.Contains(unsaved, root) {
		if err := o.FS.Walk(root, fn); err != nil {
			return err
		}
	}

	for _, file := range unsaved {
		if err := fn(file, unsavedFile(filepath.Base(file)), nil); err != nil {
			if errors.Is(err, filepath.SkipDir) || errors.Is(err, filepath.SkipAll) {
				return nil
			}

			return err
		}
	}

	return nil
}

// unsavedFiles lists the open documents at or under root that have no file on
// disk, in order, less those in a folder a scan leaves out.
func (s *Server) unsavedFiles(root string) []string {
	s.mu.RLock()

	open := make([]uri.URI, 0, len(s.documents))
	for u := range s.documents {
		open = append(open, u)
	}

	s.mu.RUnlock()

	var out []string

	for _, u := range open {
		file := fileuri.Path(u)

		rel, err := filepath.Rel(root, file)
		if file == "" || err != nil || !filepath.IsLocal(rel) || slices.ContainsFunc(strings.Split(filepath.Dir(rel), string(filepath.Separator)), cfpath.SkipScanDir) {
			continue
		}

		if _, err := s.FS.Stat(file); errors.Is(err, fs.ErrNotExist) {
			out = append(out, file)
		}
	}

	slices.Sort(out)

	return out
}

// unsavedFile describes, by its name, a document with no file on disk.
type unsavedFile string

func (f unsavedFile) Name() string     { return string(f) }
func (unsavedFile) Size() int64        { return 0 }
func (unsavedFile) Mode() fs.FileMode  { return 0o600 }
func (unsavedFile) ModTime() time.Time { return time.Time{} }
func (unsavedFile) IsDir() bool        { return false }
func (unsavedFile) Sys() any           { return nil }

func (s *Server) refsFS() vfs.FS {
	return openDocFS{FS: s.FS, srv: s}
}

// findFunctionReferences finds the call sites of the function declared at decl
// (or in docURI when decl is nil). Must be called without holding any doc lock
// because it calls releaseReadLoop(ctx).
func (s *Server) findFunctionReferences(ctx context.Context, word string, docURI uri.URI, decl *protocol.Location, includeDecl bool) []protocol.Location {
	// Which file declares the function decides two things inside refs.Find: a
	// qualified call matches only when its receiver resolves to that file, and
	// a bare call matches only when it sits in that file. Taking it from the
	// declaration rather than from the document the request arrived on is what
	// lets this be asked from a call site, which is where someone wondering
	// "who else calls this" usually has their cursor. With no declaration
	// found, the requesting document is the best guess left.
	sourceFile := cfpath.FromURI(string(docURI))
	if decl != nil {
		sourceFile = cfpath.FromURI(string(decl.URI))
	}

	// The scan reads open documents as text and the index's copies, never a
	// document's cached parse, so the editor may go on (and cancel) meanwhile.
	releaseReadLoop(ctx)

	entries := refs.Find(s.refsFS(), s.searchRootsFor(sourceFile, cfpath.FromURI(string(docURI))), &refs.Options{
		FuncName:    word,
		SourceFile:  sourceFile,
		AlsoSources: s.relatedSources(sourceFile, word),
		Resolver:    s.getResolver(),
		Done:        ctx.Done(),
	})

	// A call site always writes the name it calls, so a line the name cannot be
	// found on is a wrapped call rather than a wrong entry: keep it, pointing
	// at the line.
	locs := s.entryLocations(entries, word, false)
	locs = append(locs, s.routeReferences(word, sourceFile, s.relatedSources(sourceFile, word), ctx.Done())...)

	if includeDecl && decl != nil {
		d := *decl
		if d.Range.Start == d.Range.End {
			d.Range, _ = rangeInLine(s.entryFile(cfpath.FromURI(string(d.URI))).lineText(d.Range.Start.Line), d.Range.Start.Line, word)
		}

		locs = dedupeLocations(append([]protocol.Location{d}, locs...))
	}

	return locs
}

// componentReferences finds the places the component that component names in a
// file in dir is referred to.
func (s *Server) componentReferences(ctx context.Context, component, dir string) []protocol.Location {
	return s.componentFileReferences(ctx, component, s.getResolver().ComponentPath(component, dir))
}

// componentFileReferences is componentReferences of the component in file.
func (s *Server) componentFileReferences(ctx context.Context, component, file string) []protocol.Location {
	releaseReadLoop(ctx)

	entries := refs.Find(s.refsFS(), s.searchRootsFor(file), &refs.Options{
		Component:     component,
		ComponentFile: file,
		Resolver:      s.getResolver(),
		Done:          ctx.Done(),
	})

	// The line holds the whole dot-path; its last segment is the part worth
	// highlighting, and the part a mapping cannot have rewritten.
	name := component
	if at := strings.LastIndex(name, "."); at >= 0 {
		name = name[at+1:]
	}

	// Unlike a call site, a component ref is not always written where it is
	// recorded. The parser records the variables a reference flows into, and a
	// componentResolver can establish one from an expression that never spells
	// the resolved path — `svc = getToolkit()` is a ref to
	// packages.acme.toolkit, and "toolkit" appears nowhere on the line. So
	// the receiving variable is the fallback anchor: it is on the line in every
	// one of these shapes, which keeps resolver-established references (the
	// majority, in a resolver-configured project) out of the bin while still
	// never highlighting a whole line the reader has to search by eye.
	return s.withNames(ctx, s.entryLocations(entries, name, true), name, file)
}

// declarationOf locates the function the cursor is on, in the same order of
// preference go-to-definition uses, so the two agree about which of several
// same-named functions is meant.
func (s *Server) declarationOf(word, content string, docURI uri.URI, line, char int) *protocol.Location {
	if def := s.calledFuncAt(docURI, content, line, char); def != nil {
		return defLocation(def)
	}

	if def := s.calledByName(docURI, content, line, char); def != nil {
		return defLocation(def)
	}

	defs := s.index.LookupProject(word)

	if qualifier := parser.QualifierBeforeWord(content, line, char); qualifier != "" {
		if def := s.resolveUserFunc(qualifier, word, docURI, conv.Uint32(line)); def != nil {
			return defLocation(def)
		}

		// A qualified call whose receiver did not resolve. The one candidate
		// that is certainly wrong is this file's own same-named function: the
		// call names a receiver, so it is not calling into itself.
		// handleDefinition excludes it here for the same reason, and picking it
		// would scope the whole search to the wrong component — `dao.save()` in
		// a UserService that also declares save() would return UserService's
		// callers.
		return onlyDefOutside(defs, docURI)
	}

	for _, d := range defs {
		if d.URI == docURI {
			return defLocation(d)
		}
	}

	if loc := s.resolveSuper(word, docURI); loc != nil {
		return loc
	}

	// Only when there is exactly one candidate left. Several same-named
	// functions across the workspace give no basis for choosing, and choosing
	// wrong would scope the whole search to the wrong component.
	if len(defs) == 1 {
		return defLocation(defs[0])
	}

	return nil
}

// onlyDefOutside returns the single definition of the name outside docURI, or
// nil when there is none or more than one — several same-named functions give
// no basis for choosing, and choosing wrong scopes the search to the wrong
// component.
func onlyDefOutside(defs []*parser.FunctionDef, docURI uri.URI) *protocol.Location {
	var only *parser.FunctionDef

	for _, d := range defs {
		if d.URI == docURI {
			continue
		}

		if only != nil {
			return nil
		}

		only = d
	}

	if only == nil {
		return nil
	}

	return defLocation(only)
}

func defLocation(def *parser.FunctionDef) *protocol.Location {
	loc := funcDefLocation(def)

	return &loc
}

// entryLocations turns reference entries into LSP locations.
//
// refs.Entry carries a line number and no column — nothing that consumed it
// before needed one — so the column is recovered by finding name on the line,
// reading each file once for however many entries it holds.
//
// useVariable says what to do when the name is not on the line: try the entry's
// variable, and drop the entry if that is not there either. Off, the line
// itself is the range, which is right for a call site (it always writes the
// name it calls, so a miss means a call wrapped across lines) and wrong for a
// component ref (which may be recorded on a line that names neither).
func (s *Server) entryLocations(entries []refs.Entry, name string, useVariable bool) []protocol.Location {
	if len(entries) == 0 {
		return nil
	}

	files := make(map[string]*entryFile, 8)
	locs := make([]protocol.Location, 0, len(entries))

	for i := range entries {
		e := &entries[i]

		file, ok := files[e.File]
		if !ok {
			file = s.entryFile(e.File)
			files[e.File] = file
		}

		// Where the call stands, when the parse knew: two calls of one name on
		// a line are two places, which the first match of the name on the line
		// cannot tell apart.
		if e.HasStart {
			if rng, found := file.spanRange(e.Start, name); found {
				locs = append(locs, protocol.Location{URI: cfpath.ToURI(e.File), Range: rng})

				continue
			}
		}

		lineText := file.lineText(e.Line)

		rng, exact := rangeInLine(lineText, e.Line, name)

		if !exact && useVariable {
			if rng, exact = rangeInLine(lineText, e.Line, e.Variable); !exact {
				continue
			}
		}

		locs = append(locs, protocol.Location{URI: cfpath.ToURI(e.File), Range: rng})
	}

	return dedupeLocations(locs)
}

// entryFile is a file as the references to it are placed: its text as the scan
// read it, found once for all the references in it, and what turns a byte
// offset in that text into a position. A nil entryFile is a file that could not
// be read, and answers nothing.
type entryFile struct {
	text  string
	table parser.LineTable
	cols  *utf16Columns
}

// entryFile reads path through the filesystem the scan used.
func (s *Server) entryFile(path string) *entryFile {
	raw, err := vfs.ReadString(s.refsFS(), path)
	if err != nil {
		return nil
	}

	text, ok := cfpath.AsTextString(raw)
	if !ok {
		return nil
	}

	return &entryFile{text: text}
}

// lineText returns 0-based line without splitting the entire file.
func (f *entryFile) lineText(line uint32) string {
	if f == nil {
		return ""
	}

	if f.table == nil {
		f.table = parser.NewLineTable(f.text)
	}

	text, _ := f.table.Line(f.text, int(line))

	return text
}

// lineOf is the line of a byte offset.
func (f *entryFile) lineOf(at int) uint32 {
	if f.table == nil {
		f.table = parser.NewLineTable(f.text)
	}

	return conv.Uint32(f.table.LineOf(at))
}

// spanRange is the range of name where the parse placed a call, at byte offset
// start in the text. It answers only where name stands there: a file changed
// since the scan no longer has it, and the caller falls back to the line.
func (f *entryFile) spanRange(start int, name string) (protocol.Range, bool) {
	if f == nil || name == "" || start < 0 || start+len(name) > len(f.text) || !strings.EqualFold(f.text[start:start+len(name)], name) {
		return protocol.Range{}, false
	}

	if f.table == nil {
		f.table = parser.NewLineTable(f.text)
	}

	if f.cols == nil {
		f.cols = newUTF16Columns(f.text, f.table)
	}

	line := f.table.LineOf(start)
	col := f.cols.column(line, start)

	return protocol.Range{
		Start: protocol.Position{Line: conv.Uint32(line), Character: conv.Uint32(col)},
		End:   protocol.Position{Line: conv.Uint32(line), Character: conv.Uint32(col + lex.UTF16Len(f.text[start:start+len(name)]))},
	}, true
}

// nameRange spans name where it appears on the given line, so the client
// highlights the identifier rather than the whole line. A line the name cannot
// be found on — the reference is on a continuation line, or the file has
// changed since the scan — falls back to the whole line, which is still a
// usable place to jump to.
func nameRange(lines []string, line uint32, name string) protocol.Range {
	rng, _ := entryRange(lines, line, name)

	return rng
}

// entryRange is nameRange plus whether the name was actually found, which is
// what lets a caller drop an entry rather than point at a whole line.
func entryRange(lines []string, line uint32, name string) (protocol.Range, bool) {
	text := ""
	if int(line) < len(lines) {
		text = lines[line]
	}

	return rangeInLine(text, line, name)
}

// rangeInLine is entryRange for a caller that has the one line rather than all
// of them, so it need not split a document to look at a single row of it.
func rangeInLine(text string, line uint32, name string) (protocol.Range, bool) {
	text = strings.TrimSuffix(text, "\r")

	if start, end, ok := identSpan(text, name); ok {
		return protocol.Range{
			Start: protocol.Position{Line: line, Character: utf16Len(text[:start])},
			End:   protocol.Position{Line: line, Character: utf16Len(text[:end])},
		}, true
	}

	return protocol.Range{
		Start: protocol.Position{Line: line},
		End:   protocol.Position{Line: line, Character: utf16Len(text)},
	}, false
}

// identSpan finds name in text as a whole identifier, case-insensitively
// because CFML is. The neighbour check is what keeps "GetData" from matching
// inside "GetDataSet" and reporting a column in the wrong call.
func identSpan(text, name string) (start, end int, ok bool) {
	return identSpanFrom(text, name, 0)
}

// identSpanFrom is identSpan resumed at an offset, so a caller wanting every
// occurrence on a line — documentHighlight does — can walk them without a
// second copy of the neighbour rule.
func identSpanFrom(text, name string, from int) (start, end int, ok bool) {
	if name == "" {
		return 0, 0, false
	}

	// Skip to the positions a match could begin at, rather than asking
	// EqualFold about every one. documentHighlight runs this over the whole
	// open document on every cursor move, and EqualFold decodes UTF-8 to
	// answer, so paying it at each byte position was 21% of the request.
	seek := newFoldSeek(text, name[0], len(text)-len(name))

	for i := max(from, 0); i+len(name) <= len(text); i++ {
		if i = seek.at(i); i < 0 {
			return 0, 0, false
		}

		// EqualFold on equal-length byte slices, rather than lowercasing the
		// line first: folding can change a string's length (U+0130 lowercases
		// to two runes), which would desynchronise every offset after it.
		if !strings.EqualFold(text[i:i+len(name)], name) {
			continue
		}

		if isIdentByte(byteAt(text, i-1)) || isIdentByte(byteAt(text, i+len(name))) {
			continue
		}

		return i, i + len(name), true
	}

	return 0, 0, false
}

// foldSeek walks the positions where a case-insensitive match for a name can
// begin: those holding either case of the name's first byte.
//
// It holds a cursor per case because the obvious spelling — IndexByte for each
// case, take the lower — is quadratic on ordinary input. The letter the search
// is for is usually all over the document in one case and absent in the other,
// and the absent one's IndexByte scans to the end of the text every time it is
// asked, once per candidate position. A file with 5,000 lowercase g's and no
// capital G would scan 5,000 times over.
//
// Held, each cursor only moves forward and each search starts where the last
// one stopped, so the total is one pass per case however many candidates there
// are.
type foldSeek struct {
	text     string
	lo, up   byte
	loAt     int // next occurrence at or after the last query, -1 once exhausted
	upAt     int
	last     int // no match can begin after this
	byteWise bool
}

func newFoldSeek(text string, first byte, last int) foldSeek {
	// Above 0x80 the first byte is part of a rune whose case pair EqualFold may
	// spell with entirely different bytes, so there every position stays a
	// candidate and the scan is what it always was.
	if first >= 0x80 {
		return foldSeek{byteWise: true}
	}

	return foldSeek{
		text: text,
		lo:   lex.LowerASCII(first), up: upperASCIIByte(first),
		loAt: -2, upAt: -2,
		last: last,
	}
}

// at returns the first candidate position at or after i, or -1 when there is
// none left.
func (s *foldSeek) at(i int) int {
	if s.byteWise {
		return i
	}

	s.loAt = s.advance(s.loAt, s.lo, i)
	if s.lo == s.up {
		return s.loAt
	}

	s.upAt = s.advance(s.upAt, s.up, i)

	switch {
	case s.loAt < 0:
		return s.upAt
	case s.upAt < 0:
		return s.loAt
	default:
		return min(s.loAt, s.upAt)
	}
}

// advance moves one cursor to the next occurrence of c at or after i.
//
// at doubles as the cache and the sentinel: a position at or after i is still
// the answer and costs no search, and -1 means this case does not occur again
// anywhere ahead. Every search therefore starts at the caller's i and stops at
// the position it returns, and i only moves forward, so the scans are disjoint
// and the cursor costs one pass over the text however often it is asked.
func (s *foldSeek) advance(at int, c byte, i int) int {
	if at == -1 || at >= i {
		return at
	}

	if i > s.last {
		return -1
	}

	found := strings.IndexByte(s.text[i:s.last+1], c)
	if found < 0 {
		return -1
	}

	return i + found
}

// upperASCIIByte is lex.LowerASCII's other half, for the two bytes a
// case-insensitive match can begin with.
func upperASCIIByte(b byte) byte {
	if b >= 'a' && b <= 'z' {
		return b - 32
	}

	return b
}

func byteAt(s string, i int) byte {
	if i < 0 || i >= len(s) {
		return 0
	}

	return s[i]
}

// isIdentByte reports whether b can be part of a CFML identifier. "_" and "$"
// are identifier characters to the parser's scanner, and any byte above ASCII
// is part of some wider word rather than a boundary.
func isIdentByte(b byte) bool {
	return b >= 0x80 ||
		b >= 'a' && b <= 'z' ||
		b >= 'A' && b <= 'Z' ||
		b >= '0' && b <= '9' ||
		b == '_' || b == '$'
}

// utf16Len is the length of s in UTF-16 code units, which is what an LSP
// character offset counts unless the client negotiated otherwise. Counting
// bytes instead shifts the highlight on any line with a non-ASCII character
// before the match — a comment in prose, a name with an accent.
func utf16Len(s string) uint32 { return conv.Uint32(lex.UTF16Len(s)) }

// dedupeLocations drops repeats, keeping first-seen order. Two call sites on
// one line collapse to the same location once the column is the identifier's
// rather than the call's, and the declaration can itself be among the entries
// when a function calls itself.
func dedupeLocations(locs []protocol.Location) []protocol.Location {
	seen := make(map[protocol.Location]struct{}, len(locs))
	out := locs[:0]

	for _, l := range locs {
		if _, dup := seen[l]; dup {
			continue
		}

		seen[l] = struct{}{}

		out = append(out, l)
	}

	return out
}
