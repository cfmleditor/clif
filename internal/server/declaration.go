package server

import (
	"context"
	"encoding/json/v2"
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/vfs"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// handleDeclaration answers textDocument/declaration ("Go to Declaration"),
// the inverse of textDocument/implementation: from a method, the methods of
// the same name that its component's supertypes declare — the interfaces it
// implements, theirs, and the components it extends — which is where the
// contract a call relies on is written.
//
//   - On a method's name in a component: those supertype methods.
//   - Anywhere else: what go-to-definition answers, each method it reaches
//     lifted to the supertype methods it implements or overrides, so a call
//     lands on the interface rather than on one implementation of it.
//
// A method no supertype declares is its own declaration: the answer is then
// the definition, as for a name CFML has no separate declaration of.
func (s *Server) handleDeclaration(ctx context.Context, rawParams []byte) (any, error) {
	var params protocol.DeclarationParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, err
	}

	docURI := params.TextDocument.URI

	if fn, ok := s.methodNameAt(docURI, params.Position); ok {
		file := cfpath.FromURI(string(docURI))
		if decls := s.supertypeDeclarations(file, fn.Name); len(decls) > 0 {
			return s.stubLocations(locationsAnswer(decls)), nil
		}

		return s.stubLocations(protocol.Location{URI: docURI, Range: functionNameRange(&fn)}), nil
	}

	def, err := s.definitionAnswer(ctx, rawParams)
	if err != nil || def == nil {
		return s.stubLocations(def), err
	}

	return s.stubLocations(s.liftToDeclarations(def)), nil
}

// methodNameAt is the method whose name the cursor is on, in a component.
func (s *Server) methodNameAt(docURI uri.URI, pos protocol.Position) (parser.FunctionDef, bool) {
	if !strings.EqualFold(filepath.Ext(cfpath.FromURI(string(docURI))), ".cfc") {
		return parser.FunctionDef{}, false
	}

	defer s.lockDoc(docURI)()

	content, ok := s.getDocument(docURI)
	if !ok {
		return parser.FunctionDef{}, false
	}

	pr := s.parseResultOf(docURI)
	if pr == nil || pr.Content != content {
		pr = parser.Parse(docURI, content)
	}

	for i := range pr.Funcs {
		fn := &pr.Funcs[i]
		if fn.Generated || !fn.HasNameRange() {
			continue
		}

		if pos.Line == fn.NameLine && pos.Character >= fn.NameCol && pos.Character <= fn.NameEndCol {
			return *fn, true
		}
	}

	return parser.FunctionDef{}, false
}

// liftToDeclarations replaces each location of a definition answer that is a
// component method's name with the supertype methods that declare it, when
// any do.
func (s *Server) liftToDeclarations(def any) any {
	locs := locationsOf(def)
	if locs == nil {
		return def
	}

	out := make([]protocol.Location, 0, len(locs))
	seen := map[protocol.Location]bool{}

	add := func(l protocol.Location) {
		if !seen[l] {
			seen[l] = true
			out = append(out, l)
		}
	}

	for _, l := range locs {
		decls := s.declarationsOfMethodAt(l)
		if len(decls) == 0 {
			add(l)

			continue
		}

		for _, d := range decls {
			add(d)
		}
	}

	return locationsAnswer(out)
}

// declarationsOfMethodAt is the supertype declarations of the method whose
// name l points at, or nothing when l is not on a method's name.
func (s *Server) declarationsOfMethodAt(l protocol.Location) []protocol.Location {
	file := cfpath.FromURI(string(l.URI))
	if file == "" || !strings.EqualFold(filepath.Ext(file), ".cfc") {
		return nil
	}

	for _, fn := range s.getResolver().EnsureIndexed(file) {
		if fn.Generated || !fn.HasNameRange() || fn.NameLine != l.Range.Start.Line || fn.NameCol != l.Range.Start.Character {
			continue
		}

		return s.supertypeDeclarations(file, fn.Name)
	}

	return nil
}

// supertypeDeclarations lists the methods named name that file's supertypes
// declare: breadth first over what each component extends and implements,
// nearest first, every supertype once, file itself excluded.
func (s *Server) supertypeDeclarations(file, name string) []protocol.Location {
	res := s.getResolver()
	seen := map[string]bool{strings.ToLower(file): true}

	var (
		queue []string
		out   []protocol.Location
	)

	enqueue := func(from string) {
		extends, implements := s.supertypesOf(from)
		dir := filepath.Dir(from)

		for _, n := range append(implements, extends) {
			if n == "" {
				continue
			}

			p := res.ComponentPath(n, dir)
			if p == "" || seen[strings.ToLower(p)] {
				continue
			}

			seen[strings.ToLower(p)] = true
			queue = append(queue, p)
		}
	}

	enqueue(file)

	// Bounded as the extends walks elsewhere are, against a hierarchy that
	// resolution makes larger than any real one.
	for hops := 0; len(queue) > 0 && hops < 64; hops++ {
		p := queue[0]
		queue = queue[1:]

		for _, fn := range res.EnsureIndexed(p) {
			if fn.Generated || !strings.EqualFold(fn.Name, name) {
				continue
			}

			out = append(out, protocol.Location{URI: cfpath.ToURI(p), Range: functionNameRange(fn)})

			break
		}

		enqueue(p)
	}

	return out
}

// supertypesOf is what a component's header names: the component it extends
// and the interfaces it implements (an interface's extends names the
// interfaces it extends). The open document is read when there is one, then
// the index, then the file itself.
func (s *Server) supertypesOf(file string) (extends string, implements []string) {
	docURI := cfpath.ToURI(file)

	if content, ok := s.getDocument(docURI); ok {
		// Not the document's ParseResult: the callers do not hold its lock, and
		// an edit writes to it.
		pr := parser.ParseWithOptions(docURI, content, &parser.ParseOptions{Shallow: true})

		return pr.Extends, pr.Implements
	}

	if ext, ok := s.index.ExtendsForFile(docURI); ok {
		return ext, s.index.ImplementsForFile(docURI)
	}

	raw, err := vfs.ReadRegular(file)
	if err != nil {
		return "", nil
	}

	pr := parser.ParseWithOptions(docURI, lex.NormalizeLineBreaks(string(raw)), &parser.ParseOptions{Shallow: true})

	return pr.Extends, pr.Implements
}

// functionNameRange is where a function's name is, or the start of its line
// when the parser did not record the name.
func functionNameRange(fn *parser.FunctionDef) protocol.Range {
	if !fn.HasNameRange() {
		return protocol.Range{
			Start: protocol.Position{Line: fn.Line},
			End:   protocol.Position{Line: fn.Line},
		}
	}

	return protocol.Range{
		Start: protocol.Position{Line: fn.NameLine, Character: fn.NameCol},
		End:   protocol.Position{Line: fn.NameLine, Character: fn.NameEndCol},
	}
}

// locationsOf is the locations in a definition answer, nil when it holds none.
func locationsOf(def any) []protocol.Location {
	switch v := def.(type) {
	case protocol.Location:
		return []protocol.Location{v}
	case *protocol.Location:
		return []protocol.Location{*v}
	case []protocol.Location:
		return v
	default:
		return nil
	}
}

// locationsAnswer is one location as itself and several as a list, as the
// definition answers are.
func locationsAnswer(locs []protocol.Location) any {
	switch len(locs) {
	case 0:
		return nil
	case 1:
		return locs[0]
	default:
		return locs
	}
}
