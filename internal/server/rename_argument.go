package server

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"

	"github.com/cfmleditor/clif/internal/docs"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/refs"
)

// An argument is renamed in its method, in every override of it, and in each
// call that passes it by name. A call that may pass it in a way that cannot be
// read, an argumentCollection, refuses the rename.

// argumentTarget is an argument under the cursor.
type argumentTarget struct {
	name     string
	method   string
	filePath string
	plan     *parser.LocalRename // in filePath
	takes    []string            // the arguments of the method, lowercased
	access   string
	at       protocol.Range // the word under the cursor
	// called is set when the cursor is on a call that names the argument.
	called bool
	// refused is why the method's own text does not allow the rename.
	refused error
}

// argumentTargetAt is the argument of a component's method that the cursor is
// on: where the method declares or reads it, or the label of a call, `x` of
// `save( x = 1 )`. nil when it is on none. The caller holds the document's lock.
func (s *Server) argumentTargetAt(docURI uri.URI, pos protocol.Position) *argumentTarget {
	content, ok := s.getDocument(docURI)
	if !ok {
		return nil
	}

	line := int(pos.Line)
	char := byteCol(content, line, pos.Character)
	word := parser.WordAtPosition(content, line, char)

	if word == "" {
		return nil
	}

	lines := parser.NewLineTable(content)

	start, ok := lines.Start(line)
	if !ok {
		return nil
	}

	position := rangePositioner(content, lines)

	if def, arg, named := s.namedArgument(content, line, char, word, docURI); named {
		if def == nil || arg == nil || def.Generated || !def.URI.IsFile() {
			return nil
		}

		file := cfpath.FromURI(string(def.URI))

		text := content

		if def.URI != docURI {
			ef := s.entryFile(file)
			if ef == nil {
				return nil
			}

			text = ef.text
		}

		spans := parser.FunctionSpansOf(file, text)
		for i := range spans {
			if strings.EqualFold(spans[i].Name, def.Name) {
				if t := newArgumentTarget(file, text, spans, &spans[i], arg.Name); t != nil {
					from := wordStart(content, line, char)
					t.at = protocol.Range{Start: position(from), End: position(from + len(word))}
					t.called = true

					return t
				}
			}
		}

		return nil
	}

	at := start + char
	spans := s.functionSpansOfDoc(docURI, content)

	fn := parser.NamedFunctionAt(spans, at)
	if fn == nil {
		return nil
	}

	t := newArgumentTarget(cfpath.FromURI(string(docURI)), content, spans, fn, word)
	if t == nil {
		return nil
	}

	from := wordStart(content, line, char)
	t.at = protocol.Range{Start: position(from), End: position(from + len(word))}

	if t.plan != nil {
		// A word spelled like it, `o.x`, is another thing.
		if _, _, on := t.plan.RangeAt(at); !on {
			return nil
		}
	} else if !parser.IsArgumentCursor(content, spans, fn, at, word) {
		return nil
	}

	return t
}

// newArgumentTarget is the argument name of fn, a function of file, whose text
// is content, or nil when it has none of the name.
func newArgumentTarget(file, content string, spans []parser.FunctionSpan, fn *parser.FunctionSpan, name string) *argumentTarget {
	takes := parser.ArgumentNames(content, fn)
	if !slices.Contains(takes, strings.ToLower(name)) {
		return nil
	}

	t := &argumentTarget{name: name, method: fn.Name, filePath: file, takes: takes, access: fn.Access}
	t.plan, t.refused = parser.PlanArgumentRename(content, spans, fn, name)

	return t
}

// frameworkArguments are the arguments ColdBox, FW/1 and Mura give the methods
// they call, and TestBox its specs': by name, along with the others of the
// same method.
var frameworkArguments = map[string]bool{
	"event": true, "rc": true, "prc": true, "$": true, "m": true, "mura": true, "testresults": true, "testbox": true,
}

func (s *Server) calledArgumentBlocker(plan *parser.LocalRename, path, name string) error {
	if plan == nil || !plan.Called {
		return nil
	}

	if docs.IsBuiltinFunction(name) {
		return fmt.Errorf("cannot rename '%s': '%s' is also called, and it matches a built-in function", name, name)
	}

	if s.getResolver().LookupFuncWithExtends(path, name) != nil {
		return fmt.Errorf("cannot rename '%s': '%s' is also called, and the component or an inherited component has a function of that name", name, name)
	}

	return nil
}

// argumentRenameBlocker is why t cannot be renamed, as far as its own method
// and its name say, without a search for its callers.
func (s *Server) argumentRenameBlocker(t *argumentTarget) error {
	cannot := func(why string) error { return errors.New("cannot rename '" + t.name + "': " + why) }

	switch {
	case t.refused != nil:
		return t.refused
	case !strings.EqualFold(filepath.Ext(t.filePath), ".cfc"):
		return cannot("it is an argument of a template's function, whose callers cannot all be found")
	case strings.EqualFold(t.access, "remote"):
		return cannot(t.method + "() is remote, and a request passes its arguments by name")
	case strings.EqualFold(t.method, "onMissingMethod"):
		return cannot("the CFML engine calls " + t.method + "()")
	}

	if err := s.calledArgumentBlocker(t.plan, t.filePath, t.name); err != nil {
		return err
	}

	for _, name := range t.takes {
		if frameworkArguments[name] {
			return cannot("a framework that calls " + t.method + "() passes its arguments by name")
		}
	}

	// A bean factory names the argument after the bean it injects.
	if strings.EqualFold(t.method, "init") || strings.EqualFold(t.method, "set"+t.name) {
		if lookup := s.getResolver().SetterLookup(t.filePath); lookup != nil && lookup(t.name) != "" {
			return cannot("the bean factory passes the bean '" + t.name + "' by that name")
		}
	}

	return nil
}

// renameArgument is the edit that renames t to newName everywhere.
func (s *Server) renameArgument(t *argumentTarget, newName string) (*protocol.WorkspaceEdit, error) {
	if err := s.argumentRenameBlocker(t); err != nil {
		return nil, err
	}

	family := s.methodHierarchyFiles(t.filePath, t.method)

	target := &crossFileRenameTarget{name: t.name, filePath: t.filePath}
	if t.called {
		target.called = &t.at
	}

	if err := s.renameFamilyBlocker(family, target); err != nil {
		return nil, err
	}

	edits := map[uri.URI][]protocol.TextEdit{}

	for _, path := range family {
		if err := s.renameDeclaredArgument(t, path, newName, edits); err != nil {
			return nil, err
		}
	}

	if err := s.renamePassedArgument(t, family, newName, edits); err != nil {
		return nil, err
	}

	return s.multiDocumentEdit(edits), nil
}

// renameDeclaredArgument adds the edits to the methods of path that are t's or
// override it.
func (s *Server) renameDeclaredArgument(t *argumentTarget, path, newName string, edits map[uri.URI][]protocol.TextEdit) error {
	file := s.entryFile(path)
	if file == nil {
		return fmt.Errorf("cannot rename '%s': %s cannot be read", t.name, filepath.Base(path))
	}

	spans := parser.FunctionSpansOf(path, file.text)

	for i := range spans {
		fn := &spans[i]
		if !strings.EqualFold(fn.Name, t.method) {
			continue
		}

		where := fmt.Sprintf("%s() of %s", fn.Name, filepath.Base(path))

		takes := parser.ArgumentNames(file.text, fn)
		if !slices.Contains(takes, strings.ToLower(t.name)) {
			if slices.Contains(takes, strings.ToLower(newName)) {
				return fmt.Errorf("cannot rename '%s': %s already takes '%s'", t.name, where, newName)
			}

			continue // it calls the argument something else
		}

		if strings.EqualFold(fn.Access, "remote") {
			return fmt.Errorf("cannot rename '%s': %s is remote, and a request passes its arguments by name", t.name, where)
		}

		for _, argName := range takes {
			if frameworkArguments[argName] {
				return fmt.Errorf("cannot rename '%s': a framework that calls %s passes its arguments by name", t.name, where)
			}
		}

		if strings.EqualFold(fn.Name, "init") || strings.EqualFold(fn.Name, "set"+t.name) {
			if lookup := s.getResolver().SetterLookup(path); lookup != nil && lookup(t.name) != "" {
				return fmt.Errorf("cannot rename '%s': the bean factory passes the bean '%s' by that name in %s", t.name, t.name, where)
			}
		}

		plan, err := parser.PlanArgumentRename(file.text, spans, fn, t.name)
		if err == nil {
			err = s.calledArgumentBlocker(plan, path, t.name)
		}

		if err == nil {
			err = checkNewName(plan, newName)
		}

		if err != nil {
			if cfpath.SamePath(path, t.filePath) {
				return err
			}

			return fmt.Errorf("in %s: %w", where, err)
		}

		for _, r := range plan.Ranges {
			if err := addEdit(edits, path, file, r[0], t.name, newName); err != nil {
				return err
			}
		}
	}

	return nil
}

// addEdit adds the edit of name, at the offset start of file, to edits.
func addEdit(edits map[uri.URI][]protocol.TextEdit, path string, file *entryFile, start int, name, newName string) error {
	rng, placed := file.spanRange(start, name)
	if !placed {
		return fmt.Errorf("cannot rename '%s': a use of it in %s could not be placed", name, filepath.Base(path))
	}

	u := cfpath.ToURI(path)
	edits[u] = append(edits[u], protocol.TextEdit{Range: rng, NewText: newName})

	return nil
}

// renamePassedArgument adds the edits to the calls that pass t by name.
func (s *Server) renamePassedArgument(t *argumentTarget, family []string, newName string, edits map[uri.URI][]protocol.TextEdit) error {
	also := slices.DeleteFunc(slices.Clone(family), func(path string) bool { return cfpath.SamePath(path, t.filePath) })

	entries := refs.Find(s.refsFS(), s.searchRootsFor(append([]string{t.filePath}, also...)...), &refs.Options{
		FuncName: t.method, SourceFile: t.filePath, AlsoSources: also, Resolver: s.getResolver(), Explain: true,
	})

	if strings.EqualFold(t.method, "init") {
		constructed, err := s.constructorUses(t, family)
		if err != nil {
			return err
		}

		entries = append(entries, constructed...)
	}

	files := map[string]*entryFile{}

	for i := range entries {
		e := &entries[i]

		file, read := files[e.File]
		if !read {
			file = s.entryFile(e.File)
			files[e.File] = file
		}

		if err := s.renamePassedIn(t, e, file, newName, edits); err != nil {
			return fmt.Errorf("cannot safely rename '%s': the call at %s:%d %w", t.name, filepath.Base(e.File), e.Line+1, err)
		}
	}

	return nil
}

// constructorUses scans the workspace once to reject bean-factory initArg
// bindings naming t.name and collect `new` constructions of any component in
// family.
func (s *Server) constructorUses(t *argumentTarget, family []string) ([]refs.Entry, error) {
	var found []refs.Entry

	res := s.getResolver()
	member := make(map[string]bool, len(family)+1)
	searchFor := make([]string, 0, len(family)+1)
	searchFor = append(searchFor, t.filePath)

	for _, path := range family {
		member[strings.ToLower(filepath.Clean(path))] = true
		searchFor = append(searchFor, path)
	}

	for _, file := range cfpath.CollectCFML(s.refsFS(), s.searchRootsFor(searchFor...)) {
		ef := s.entryFile(file)
		if ef == nil {
			continue
		}

		if at, hit := findInitArgNamed(ef.text, t.name); hit {
			return nil, fmt.Errorf("cannot rename '%s': a bean factory may be given it by name at %s:%d", t.name, filepath.Base(file), ef.lineOf(at)+1)
		}

		if lex.IndexFold(ef.text, "new") < 0 {
			continue
		}

		for _, n := range parser.ComponentNames(ef.text) {
			at := n.Start + strings.LastIndexByte(n.Name, '.') + 1
			if at > len(ef.text) || !constructs(ef.text[:at]) {
				continue
			}

			if path := res.ComponentPath(n.Name, filepath.Dir(file)); path == "" || !member[strings.ToLower(filepath.Clean(path))] {
				continue
			}

			found = append(found, refs.Entry{
				File: file, Component: n.Name, Line: ef.lineOf(at), Resolved: true, Start: at, HasStart: true,
			})
		}
	}

	return found, nil
}

// constructs reports whether before, the text up to the last word of a
// component's name, ends with `new` and the rest of the name: `new models.`.
func constructs(before string) bool {
	at := len(before)
	for at > 0 && (lex.IsIdent(before[at-1]) || before[at-1] == '.' || before[at-1] == '"' || before[at-1] == '\'') {
		at--
	}

	word := strings.TrimRight(before[:at], " \t\r\n")

	return len(word) < at && len(word) >= len("new") && strings.EqualFold(word[len(word)-len("new"):], "new") &&
		(len(word) == len("new") || !lex.IsIdent(word[len(word)-len("new")-1]))
}

// findInitArgNamed reports whether text passes name to a bean factory via
// `initArguments = { ... }` or `.initArg( ... )`, bounded to that call or
// expression and ignoring comments.
func findInitArgNamed(text, name string) (int, bool) {
	if lex.IndexFold(text, "initArg") < 0 {
		return -1, false
	}

	for _, reg := range parser.ClassifyRegions(text) {
		switch reg.Kind {
		case parser.RegionScript:
			if at, ok := scanInitArg(reg.Text, reg.Offset, name); ok {
				return at, true
			}
		case parser.RegionTag:
			for _, tag := range parser.CFTags(reg.Text) {
				if tag.Close || lex.IndexFold(tag.Text(), "initArg") < 0 {
					continue
				}

				if at, ok := scanInitArg(tag.Text(), reg.Offset+tag.Start, name); ok {
					return at, true
				}
			}
		case parser.RegionSkip:
		}
	}

	return -1, false
}

func scanInitArg(src string, base int, name string) (int, bool) {
	sc := parser.NewScriptScanner(src)
	tok := sc.NextSkipComments()

	for tok.Kind != parser.TokEOF {
		if tok.Kind != parser.TokIdent || !lex.HasPrefixFold(tok.Value, "initArg") {
			tok = sc.NextSkipComments()

			continue
		}

		start := base + tok.Offset
		prev := tok
		depth := 0
		seenValue := false
		tok = sc.NextSkipComments()

		for tok.Kind != parser.TokEOF {
			if depth == 0 {
				if tok.Kind == parser.TokSemicolon || tok.Kind == parser.TokComma ||
					tok.Kind == parser.TokRParen || tok.Kind == parser.TokRBrace ||
					tok.Kind == parser.TokRBracket || tok.Kind == parser.TokGT {
					break
				}

				if seenValue && parser.LineEndsStatement(prev, tok) {
					break
				}
			}

			switch tok.Kind {
			case parser.TokLParen, parser.TokLBrace, parser.TokLBracket:
				depth++
				seenValue = true
			case parser.TokRParen, parser.TokRBrace, parser.TokRBracket:
				depth--
				if depth == 0 && seenValue {
					tok = sc.NextSkipComments()

					goto nextInitArg
				}
			case parser.TokIdent:
				if strings.EqualFold(tok.Value, name) {
					return start, true
				}

				seenValue = true
			case parser.TokString:
				if hasName(tok.Value, name) {
					return start, true
				}

				seenValue = true
			case parser.TokNumber:
				seenValue = true
			default:
			}

			prev = tok
			tok = sc.NextSkipComments()
		}

	nextInitArg:
	}

	return -1, false
}

// hasName reports whether name is a word of text.
func hasName(text, name string) bool {
	for from := 0; ; {
		at := lex.IndexFoldFrom(text, name, from)
		if at < 0 {
			return false
		}

		from = at + len(name)
		if (at == 0 || !lex.IsIdent(text[at-1])) && (from == len(text) || !lex.IsIdent(text[from])) {
			return true
		}
	}
}

// renamePassedIn adds the edit to the call e, in file, or says why it cannot be
// followed.
func (s *Server) renamePassedIn(t *argumentTarget, e *refs.Entry, file *entryFile, newName string, edits map[uri.URI][]protocol.TextEdit) error {
	if file == nil || !e.HasStart {
		return errors.New("could not be placed")
	}

	if e.ByName {
		if namedCallPasses(file.text, e.Start, t.name) {
			return errors.New("names the method in a string, and may pass it")
		}

		return nil
	}

	named, collection, ok := parser.CallArguments(file.text, calledNameEnd(file.text, e.Start))
	if !ok {
		return errors.New("could not be read")
	}

	if collection {
		return errors.New("passes an argumentCollection, whose keys name the arguments")
	}

	at := slices.IndexFunc(named, func(a parser.CallArgument) bool { return strings.EqualFold(a.Name, t.name) })
	if at < 0 {
		return nil
	}

	switch {
	case !e.Resolved && e.Reason != "":
		return errors.New("passes it, and may be of another component's method (" + e.Reason + ")")
	case !e.Resolved || e.Shared:
		return errors.New("passes it, and may be of another component's method")
	case !strings.EqualFold(t.name, newName) && slices.ContainsFunc(named, func(a parser.CallArgument) bool { return strings.EqualFold(a.Name, newName) }):
		return errors.New("already passes '" + newName + "'")
	}

	return addEdit(edits, e.File, file, named[at].Start, t.name, newName)
}

// calledNameEnd is the end of the called name at start: a method's, or the
// component's of `new models.User( … )`.
func calledNameEnd(text string, start int) int {
	end := min(max(start, 0), len(text))
	for end < len(text) && (lex.IsIdent(text[end]) || text[end] == '.') {
		end++
	}

	// new "models.User"( … )
	if end < len(text) && (text[end] == '"' || text[end] == '\'') {
		end++
	}

	return end
}

// namedCallPasses reports whether the call by name at start of text may pass
// the argument name: any but a <cfinvoke> may, and a <cfinvoke> does when the
// name, or an argumentCollection, is a word of it up to </cfinvoke>.
func namedCallPasses(text string, start int, name string) bool {
	start = min(max(start, 0), len(text))

	from := strings.LastIndexByte(text[:start], '<')
	if from < 0 || !lex.HasPrefixFold(text[from:], "<cfinvoke") {
		return true
	}

	call := text[from:]

	end := len(call)
	if tags := parser.CFTags(call); len(tags) > 0 {
		end = tags[0].End
	}

	if call[max(end-2, 0)] != '/' {
		if shut := lex.IndexFold(call, "</cfinvoke>"); shut >= 0 {
			end = shut
		}
	}

	return lex.IndexFold(call[:end], "argumentcollection") >= 0 || hasName(call[:end], name)
}
