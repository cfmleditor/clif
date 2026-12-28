package server

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// namedArgument is the function whose argument the word at line and char
// names, `title` of `save( title="a" )`, and that argument. ok is whether the
// word names one, of whatever function: def is nil when that is not known or
// has none of the name.
func (s *Server) namedArgument(content string, line, char int, word string, docURI uri.URI) (def *parser.FunctionDef, arg *parser.Argument, ok bool) {
	text := parser.LineTextAt(content, line)
	if parser.QualifierBeforeWord(content, line, char) != "" || !namesArgument(content, line, char) && !colonFollows(text, char) {
		return nil, nil, false
	}

	start, found := parser.NewLineTable(content).Start(line)
	if !found {
		return nil, nil, false
	}

	end := wordStart(content, line, char) - start + len(word)
	if end < 0 || end > len(text) {
		return nil, nil, false
	}

	call := s.parseResultOf(docURI).SignatureCallAt(content, line, utf16Len(text[:end]))
	if call.Name == "" || !call.StartsArgument {
		return nil, nil, false
	}

	if component, isNew := constructed(content, &call); isNew {
		def = s.getResolver().ResolveFunc(component, "init", filepath.Dir(cfpath.FromURI(string(docURI))))
	} else {
		def = s.calledAround(docURI, content, &call, line).def
	}

	if def == nil {
		return nil, nil, true
	}

	for i := range def.Arguments {
		if arg := &def.Arguments[i]; strings.EqualFold(arg.Name, word) {
			return def, arg, true
		}
	}

	return nil, nil, true
}

// colonFollows reports whether the word at char of text is followed by a
// colon, as `title: 1` names an argument.
func colonFollows(text string, char int) bool {
	end := min(max(char, 0), len(text))
	for end < len(text) && parser.IsWordChar(text[end]) {
		end++
	}

	rest := strings.TrimLeft(text[end:], " \t")

	return strings.HasPrefix(rest, ":") && !strings.HasPrefix(rest, "::")
}

// argumentLocation is where def declares the argument name, in content, the
// text of def's file, or nil when that is not found: a generated setter's is
// declared nowhere.
func (s *Server) argumentLocation(def *parser.FunctionDef, name, content string) *protocol.Location {
	lines := parser.NewLineTable(content)

	spans := s.functionSpansOfDoc(def.URI, content)
	for i := range spans {
		sp := &spans[i]
		if !strings.EqualFold(sp.Name, def.Name) {
			continue
		}

		first, last := lines.LineOf(sp.Start), lines.LineOf(max(sp.End-1, sp.Start))

		for _, v := range s.documentVars(def.URI, content) {
			if v.Scope != parser.ScopeArguments || !strings.EqualFold(v.Name, name) {
				continue
			}

			// A tag's argument is known by its line.
			if v.NameStart > 0 && v.NameStart >= sp.Start && v.NameStart < sp.End ||
				v.NameStart <= 0 && int(v.Line) >= first && int(v.Line) <= last {
				return varLocation(def.URI, content, v, name)
			}
		}
	}

	return nil
}

// namedArgumentDef is where the argument the word at line and char names is
// declared, or else its function. ok is whether the word names one.
func (s *Server) namedArgumentDef(content string, line, char int, word string, docURI uri.URI) (loc *protocol.Location, ok bool) {
	def, arg, ok := s.namedArgument(content, line, char, word, docURI)
	if def == nil {
		return nil, ok
	}

	if file := s.entryFile(cfpath.FromURI(string(def.URI))); file != nil {
		if loc := s.argumentLocation(def, arg.Name, file.text); loc != nil {
			return loc, true
		}
	}

	return defLocation(def), true
}

// argumentReferences finds the uses of an argument asked for from its
// declaration, a use, or a call that passes it by name: those in its function,
// and the calls that name it. ok is whether the word is an argument.
func (s *Server) argumentReferences(ctx context.Context, word, content string, docURI uri.URI, line, char int, includeDecl bool) ([]protocol.Location, bool) {
	if def, arg, named := s.namedArgument(content, line, char, word, docURI); named {
		if def == nil {
			return nil, true
		}

		file := s.entryFile(cfpath.FromURI(string(def.URI)))
		if file == nil {
			return nil, true
		}

		loc := s.argumentLocation(def, arg.Name, file.text)
		if loc == nil {
			return nil, true
		}

		content, docURI, line = file.text, def.URI, int(loc.Range.Start.Line)
		char = byteCol(content, line, loc.Range.Start.Character)
	}

	locs, ok := s.variableReferences(word, content, docURI, line, char, includeDecl)
	if !ok {
		return nil, false
	}

	fn := s.functionOfArgument(word, content, docURI, line, char)
	if fn == nil {
		return locs, true
	}

	nameLine, nameChar := parser.PositionAt(content, fn.nameAt)
	calls := s.functionReferences(ctx, fn.name, content, docURI, nameLine, nameChar, false)

	// `new User( id=1 )` calls init().
	if strings.EqualFold(fn.name, "init") {
		path := cfpath.FromURI(string(docURI))
		name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		calls = append(calls, s.componentReferences(ctx, name, filepath.Dir(path))...)
	}

	files := map[uri.URI]*entryFile{}

	for i := range calls {
		call := &calls[i]

		file, read := files[call.URI]
		if !read {
			file = s.entryFile(cfpath.FromURI(string(call.URI)))
			files[call.URI] = file
		}

		locs = append(locs, s.argumentPassed(call, file, word)...)
	}

	return dedupeLocations(locs), true
}

// argumentOwner is a function that declares an argument.
type argumentOwner struct {
	name   string
	nameAt int
}

// functionOfArgument is the named function whose argument word is at line and
// char, or nil when it is a variable, or a closure's.
func (s *Server) functionOfArgument(word, content string, docURI uri.URI, line, char int) *argumentOwner {
	q, ok := s.newVarQuery(word, content, docURI, parser.NewLineTable(content), line, char)
	if !ok {
		return nil
	}

	if _, _, closure := closureDeclaring(content, q.spans, q.at, word); closure {
		return nil
	}

	scope, scoped := parser.ScopeForPrefix(parser.QualifierBeforeWord(content, line, char))

	decl, ok := resolveVariableBinding(q.vars, content, word, line, scoped, scope)
	if !ok || decl.Scope != parser.ScopeArguments {
		return nil
	}

	sp := enclosingFuncSpan(q.spans, q.at)
	if sp == nil || sp.Name == "" {
		return nil
	}

	for _, def := range s.funcsForFile(docURI, cfpath.FromURI(string(docURI))) {
		if !strings.EqualFold(def.Name, sp.Name) || !def.HasNameRange() {
			continue
		}

		if start, ok := q.lines.Start(int(def.NameLine)); ok {
			if at := start + byteCol(content, int(def.NameLine), def.NameCol); at >= sp.Start && at < sp.End {
				return &argumentOwner{name: def.Name, nameAt: at}
			}
		}
	}

	return nil
}

// argumentPassed is where the call, in file, passes the argument name by its
// name, in itself or in the struct it passes as its argumentCollection.
func (s *Server) argumentPassed(call *protocol.Location, file *entryFile, name string) []protocol.Location {
	end, ok := file.offset(call.Range.End)
	if !ok {
		return nil
	}

	passed := parser.ArgumentPassed(file.text, end, name)

	at := passed.At
	if passed.Collection[1] > 0 {
		at = append(at, s.collectionKey(call.URI, file, passed.Collection, name)...)
	}

	locs := make([]protocol.Location, 0, len(at))

	for _, start := range at {
		if use, ok := file.spanRange(start, name); ok {
			locs = append(locs, protocol.Location{URI: call.URI, Range: use})
		}
	}

	return locs
}

// collectionKey is where file gives the struct variable at the byte range at,
// which a call passes its arguments in, the key name before that call. What a
// function hands on with `argumentCollection=arguments` is its own argument of
// the name.
func (s *Server) collectionKey(docURI uri.URI, file *entryFile, at [2]int, name string) []int {
	scoped := false

	var scope parser.Scope

	variable, from := file.text[at[0]:at[1]], at[0]
	if strings.EqualFold(variable, "arguments") {
		return s.argumentHandedOn(docURI, file, at[0], name)
	}

	if prefix, rest, dotted := strings.Cut(variable, "."); dotted {
		if scope, scoped = parser.ScopeForPrefix(prefix); !scoped || strings.Contains(rest, ".") {
			return nil // a struct in another
		}

		variable, from = rest, from+len(prefix)+1
	}

	line, char := parser.PositionAt(file.text, from)

	q, ok := s.newVarQuery(variable, file.text, docURI, file.table, line, char)
	if !ok {
		return nil
	}

	uses, _ := q.occurrences(scoped, scope)

	return parser.KeyWritten(file.text, uses, name, at[0])
}

// argumentHandedOn is where the function around byte at declares the argument
// name, and gives it a value before at.
func (s *Server) argumentHandedOn(docURI uri.URI, file *entryFile, at int, name string) []int {
	spans := s.functionSpansOfDoc(docURI, file.text)

	fn := enclosingFuncSpan(spans, at)
	if fn == nil {
		return nil
	}

	var out []int

	if loc := s.argumentLocation(&parser.FunctionDef{Name: fn.Name, URI: docURI}, name, file.text); loc != nil {
		if start, ok := file.offset(loc.Range.Start); ok {
			out = append(out, start)
		}
	}

	for _, use := range parser.FindVariableOccurrences(file.text, name, parser.ScopeArguments, fn, spans, nil, false) {
		if use.Start < at && parser.AssignedAt(file.text, use.End) {
			out = append(out, use.Start)
		}
	}

	return out
}

// offset is where pos stands in the file's text, and whether it does.
func (f *entryFile) offset(pos protocol.Position) (int, bool) {
	if f == nil {
		return 0, false
	}

	line := f.lineText(pos.Line) // which makes the table

	start, ok := f.table.Start(int(pos.Line))
	if !ok {
		return 0, false
	}

	start += lineByteCol(line, pos.Character)

	return start, start <= len(f.text)
}
