package server

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/confine"
	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/frameworkapi"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/refs"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

type crossFileTargetKind uint8

const (
	crossFileMethod crossFileTargetKind = iota + 1
	crossFileProperty
)

type crossFileRenameTarget struct {
	kind    crossFileTargetKind
	name    string
	declRng protocol.Range
	uri     uri.URI
	// called is where the function is called, when the cursor is on a call
	// rather than on the declaration.
	called   *protocol.Range
	pr       *parser.ParseResult
	content  string
	filePath string
}

// crossFileTargetAt is the method or property of a component that the cursor is
// on: its declaration, or for a method a call that reaches it. The caller holds
// the document's lock.
func (s *Server) crossFileTargetAt(docURI uri.URI, pos protocol.Position) (*crossFileRenameTarget, bool) {
	content, ok := s.getDocument(docURI)
	if !ok {
		return nil, false
	}

	if t, ok := s.declaredTargetAt(docURI, content, pos); ok {
		return t, true
	}

	return s.calledTargetAt(docURI, content, pos)
}

// calledTargetAt is the method the call under the cursor reaches, as
// go-to-definition follows it.
func (s *Server) calledTargetAt(docURI uri.URI, content string, pos protocol.Position) (*crossFileRenameTarget, bool) {
	line := int(pos.Line)
	char := byteCol(content, line, pos.Character)

	def, at, end := s.routedFuncAt(cfpath.FromURI(string(docURI)), content, line, char)
	if def == nil {
		if def = s.calledFuncAt(docURI, content, line, char); def != nil {
			at = wordStart(content, line, char)
			end = at + len(def.Name)
		}
	}

	if def == nil || !def.URI.IsFile() {
		return nil, false
	}

	file := cfpath.FromURI(string(def.URI))
	if !strings.EqualFold(filepath.Ext(file), ".cfc") {
		return nil, false
	}

	if end > len(content) || !strings.EqualFold(content[at:end], def.Name) {
		return nil, false
	}

	// Declared where the text now has it, not where the index last saw it.
	for _, fn := range s.funcsForFile(def.URI, file) {
		if fn.Generated || !fn.HasNameRange() || !strings.EqualFold(fn.Name, def.Name) {
			continue
		}

		position := rangePositioner(content, parser.NewLineTable(content))

		return &crossFileRenameTarget{
			kind: crossFileMethod,
			name: fn.Name,
			declRng: protocol.Range{
				Start: protocol.Position{Line: fn.NameLine, Character: fn.NameCol},
				End:   protocol.Position{Line: fn.NameLine, Character: fn.NameEndCol},
			},
			uri:      def.URI,
			called:   &protocol.Range{Start: position(at), End: position(end)},
			filePath: file,
		}, true
	}

	return nil, false
}

// declaredTargetAt is the method or property declared under the cursor.
func (s *Server) declaredTargetAt(docURI uri.URI, content string, pos protocol.Position) (*crossFileRenameTarget, bool) {
	file := cfpath.FromURI(string(docURI))
	if !strings.EqualFold(filepath.Ext(file), ".cfc") {
		return nil, false
	}

	pr := s.parseResultOf(docURI)
	if pr == nil || pr.Content != content {
		pr = parser.Parse(docURI, content)
	}

	// 1. Check declared method names.
	for i := range pr.Funcs {
		fn := &pr.Funcs[i]
		if fn.Generated || !fn.HasNameRange() {
			continue
		}

		if pos.Line == fn.NameLine && pos.Character >= fn.NameCol && pos.Character <= fn.NameEndCol {
			return &crossFileRenameTarget{
				kind: crossFileMethod,
				name: fn.Name,
				declRng: protocol.Range{
					Start: protocol.Position{Line: fn.NameLine, Character: fn.NameCol},
					End:   protocol.Position{Line: fn.NameLine, Character: fn.NameEndCol},
				},
				uri:      docURI,
				pr:       pr,
				content:  content,
				filePath: file,
			}, true
		}
	}

	// 2. Check declared property names.
	for _, p := range pr.PropertySymbols() {
		if p.Line != pos.Line {
			continue
		}

		lineText, ok := pr.LineText(int(p.Line))
		if !ok {
			continue
		}

		if startCol, endCol, found := findPropNameCols(lineText, p.Name); found {
			if pos.Character >= startCol && pos.Character <= endCol {
				return &crossFileRenameTarget{
					kind: crossFileProperty,
					name: p.Name,
					declRng: protocol.Range{
						Start: protocol.Position{Line: p.Line, Character: startCol},
						End:   protocol.Position{Line: p.Line, Character: endCol},
					},
					pr:       pr,
					content:  content,
					filePath: file,
				}, true
			}
		}
	}

	return nil, false
}

func findPropNameCols(lineText, name string) (startCol, endCol uint32, ok bool) {
	if name == "" {
		return 0, 0, false
	}

	// 1. Prefer explicit `name="foo"` or `name='foo'` attribute value.
	if s, e, found := findTagAttrValue(lineText, 0, len(lineText), "name"); found && strings.EqualFold(lineText[s:e], name) {
		return conv.Uint32(lex.UTF16Len(lineText[:s])), conv.Uint32(lex.UTF16Len(lineText[:e])), true
	}

	// 2. Shorthand `property [type] <name> [= default];`: take the last whole-word
	// match before any `=`, `;`, or `{`, so `property user user;` selects the
	// property name rather than the type.
	limit := len(lineText)
	if idx := strings.IndexAny(lineText, "=;{"); idx >= 0 {
		limit = idx
	}

	prefix := lineText[:limit]

	lastPos := -1
	from := 0

	for {
		pos := lex.IndexFoldFrom(prefix, name, from)
		if pos < 0 {
			break
		}

		end := pos + len(name)

		beforeOK := pos == 0 || !isSemIdentByte(prefix[pos-1])
		afterOK := end >= limit || !isSemIdentByte(prefix[end])

		if beforeOK && afterOK {
			lastPos = pos
		}

		from = pos + 1
	}

	if lastPos < 0 {
		return 0, 0, false
	}

	return conv.Uint32(lex.UTF16Len(lineText[:lastPos])), conv.Uint32(lex.UTF16Len(lineText[:lastPos+len(name)])), true
}

func (s *Server) prepareCrossFileRename(docURI uri.URI, pos protocol.Position) (protocol.PrepareRenamePlaceholder, bool) {
	t, ok := s.crossFileTargetAt(docURI, pos)
	if !ok {
		return protocol.PrepareRenamePlaceholder{}, false
	}

	if t.called != nil {
		return protocol.PrepareRenamePlaceholder{Range: *t.called, Placeholder: t.name}, true
	}

	return protocol.PrepareRenamePlaceholder{
		Range:       t.declRng,
		Placeholder: t.name,
	}, true
}

func (s *Server) performCrossFileRename(docURI uri.URI, pos protocol.Position, newName string) (*protocol.WorkspaceEdit, error) {
	t, ok := s.crossFileTargetAt(docURI, pos)
	if !ok {
		return nil, parser.ErrNoVariable
	}

	if err := checkCrossFileIdentifier(newName); err != nil {
		return nil, err
	}

	switch t.kind {
	case crossFileMethod:
		return s.renameComponentMethod(t, newName)
	case crossFileProperty:
		return s.renameComponentProperty(docURI, t, newName)
	default:
		return nil, parser.ErrNoVariable
	}
}

func checkCrossFileIdentifier(name string) error {
	if name == "" || (!lex.IsWordStart(name[0]) && name[0] != '_' && name[0] != '$') {
		return errors.New("'" + name + "' is not a valid CFML identifier")
	}

	for i := 1; i < len(name); i++ {
		if !lex.IsWord(name[i]) && name[i] != '$' {
			return errors.New("'" + name + "' is not a valid CFML identifier")
		}
	}

	if parser.ClassifyVariableName(name) == parser.NameReserved {
		return errors.New("'" + name + "' is reserved")
	}

	return nil
}

// engineCalls reports whether the engine itself calls the method name of the
// component in path: a constructor, a missing method's handler, and the events
// of an Application.cfc.
func engineCalls(path, name string) bool {
	switch strings.ToLower(name) {
	case "init", "onmissingmethod":
		return true
	case "onapplicationstart", "onapplicationend", "onsessionstart", "onsessionend",
		"onrequeststart", "onrequest", "onrequestend", "oncfcrequest", "onerror",
		"onabort", "onmissingtemplate":
		return strings.EqualFold(filepath.Base(path), "Application.cfc")
	}

	return false
}

func (s *Server) renameComponentMethod(t *crossFileRenameTarget, newName string) (*protocol.WorkspaceEdit, error) {
	if engineCalls(t.filePath, t.name) {
		return nil, fmt.Errorf("cannot rename '%s': the CFML engine calls it by that name", t.name)
	}

	res := s.getResolver()
	familyFiles := s.methodHierarchyFiles(t.filePath, t.name)

	// A bean factory injects the bean `mailer` by calling setMailer, which no
	// source shows.
	if len(t.name) > len("set") && lex.HasPrefixFold(t.name, "set") {
		bean := t.name[len("set"):]

		for _, path := range familyFiles {
			if lookup := res.SetterLookup(path); lookup != nil && lookup(bean) != "" {
				return nil, fmt.Errorf("cannot rename '%s': the bean factory calls it by that name to inject '%s'", t.name, bean)
			}
		}
	}

	if err := s.renameFamilyBlocker(familyFiles, t); err != nil {
		return nil, err
	}

	editsByURI := map[uri.URI][]protocol.TextEdit{
		t.uri: {{Range: t.declRng, NewText: newName}},
	}

	// Rename every declaration of t.name across the entire extends/implements
	// hierarchy, refusing if any member already declares newName or lacks a
	// located declaration range.
	for _, path := range familyFiles {
		fileURI := cfpath.ToURI(path)
		funcs := s.funcsForFile(fileURI, path)

		var declFn *parser.FunctionDef

		for _, fn := range funcs {
			if fn.Generated {
				continue
			}

			if !strings.EqualFold(t.name, newName) && strings.EqualFold(fn.Name, newName) {
				return nil, fmt.Errorf("component '%s' already declares a method named '%s'", filepath.Base(path), newName)
			}

			if strings.EqualFold(fn.Name, t.name) && declFn == nil {
				declFn = fn
			}
		}

		if declFn == nil || cfpath.SamePath(path, t.filePath) {
			continue
		}

		if !declFn.HasNameRange() {
			return nil, fmt.Errorf("cannot safely rename '%s': declaration range unavailable in '%s'", t.name, filepath.Base(path))
		}

		editsByURI[fileURI] = append(editsByURI[fileURI], protocol.TextEdit{
			Range: protocol.Range{
				Start: protocol.Position{Line: declFn.NameLine, Character: declFn.NameCol},
				End:   protocol.Position{Line: declFn.NameLine, Character: declFn.NameEndCol},
			},
			NewText: newName,
		})
	}

	alsoSources := make([]string, 0, len(familyFiles))
	for _, path := range familyFiles {
		if !cfpath.SamePath(path, t.filePath) {
			alsoSources = append(alsoSources, path)
		}
	}

	// Collect workspace-wide call sites targeting any type in the method's
	// hierarchy: the calls of it, and not of what calls it (a wrapper keeps
	// its name).
	entries := refs.Find(s.refsFS(), s.searchRootsFor(append([]string{t.filePath}, alsoSources...)...), &refs.Options{
		FuncName:    t.name,
		SourceFile:  t.filePath,
		AlsoSources: alsoSources,
		Resolver:    res,
		Explain:     true,
	})

	// Each caller file is read and split once, however many calls it holds.
	callerFiles := map[string]*entryFile{}

	for i := range entries {
		e := &entries[i]
		if e.ByName {
			continue // renameNamedCalls edits it, or refuses
		}

		if !e.Resolved {
			if e.Reason == "" {
				e.Reason = "what it is called on is only known when it runs"
			}

			return nil, fmt.Errorf("cannot safely rename '%s': unresolved/ambiguous call at %s:%d (%s)", t.name, filepath.Base(e.File), e.Line+1, e.Reason)
		}

		if e.Shared {
			return nil, fmt.Errorf("cannot safely rename '%s': the call at %s:%d may also be on another component that has the method", t.name, filepath.Base(e.File), e.Line+1)
		}

		cf, read := callerFiles[e.File]
		if !read {
			cf = s.entryFile(e.File)
			callerFiles[e.File] = cf
		}

		// Where the parse placed the call, whatever its receiver and however
		// many lines it is written over. One it could not place is not left
		// behind in silence.
		rng, placed := cf.spanRange(e.Start, t.name)
		if !e.HasStart || !placed {
			return nil, fmt.Errorf("cannot safely rename '%s': the call at %s:%d could not be placed", t.name, filepath.Base(e.File), e.Line+1)
		}

		callerURI := cfpath.ToURI(e.File)
		editsByURI[callerURI] = append(editsByURI[callerURI], protocol.TextEdit{Range: rng, NewText: newName})
	}

	if err := s.renameNamedCalls(t.name, newName, familyFiles, editsByURI); err != nil {
		return nil, err
	}

	moved, err := s.renameRoutes(t, newName, familyFiles, editsByURI)
	if err != nil {
		return nil, err
	}

	edit := s.multiDocumentEdit(editsByURI)
	edit.DocumentChanges = append(edit.DocumentChanges, moved...)

	return edit, nil
}

func (s *Server) renameComponentProperty(docURI uri.URI, t *crossFileRenameTarget, newName string) (*protocol.WorkspaceEdit, error) {
	if t.pr.Accessors {
		return nil, fmt.Errorf("cannot safely rename property '%s': component has accessors=true (generated getter/setter callers would break)", t.name)
	}

	if t.pr.Persistent {
		return nil, fmt.Errorf("cannot safely rename property '%s': the component is a persistent entity, whose property names its column, its accessors and its queries", t.name)
	}

	if !strings.EqualFold(t.name, newName) {
		for _, p := range t.pr.PropertySymbols() {
			if strings.EqualFold(p.Name, newName) {
				return nil, fmt.Errorf("component already declares a property named '%s'", newName)
			}
		}
	}

	if err := s.propertyRenameBlocker(docURI, t, newName); err != nil {
		return nil, err
	}

	edits := []protocol.TextEdit{{Range: t.declRng, NewText: newName}}
	posOf := rangePositioner(t.content, parser.NewLineTable(t.content))

	for _, o := range s.propertyOccurrences(docURI, t.content, t.name) {
		edits = append(edits, protocol.TextEdit{
			Range:   protocol.Range{Start: posOf(o.Start), End: posOf(o.End)},
			NewText: newName,
		})
	}

	return s.multiDocumentEdit(map[uri.URI][]protocol.TextEdit{docURI: edits}), nil
}

func (s *Server) multiDocumentEdit(editsByURI map[uri.URI][]protocol.TextEdit) *protocol.WorkspaceEdit {
	// Deduplicate and sort edits per URI.
	uris := make([]uri.URI, 0, len(editsByURI))
	for u, list := range editsByURI {
		if len(list) == 0 {
			continue
		}

		editsByURI[u] = dedupSortEdits(list)
		uris = append(uris, u)
	}

	slices.Sort(uris)

	s.mu.RLock()
	versioned := s.clientDocChanges
	versions := make(map[uri.URI]*int32, len(uris))

	for _, u := range uris {
		if v, known := s.docVersions[u]; known {
			vc := v
			versions[u] = &vc
		}
	}

	s.mu.RUnlock()

	if !versioned {
		changes := make(map[uri.URI][]protocol.TextEdit, len(uris))
		for _, u := range uris {
			changes[u] = editsByURI[u]
		}

		return &protocol.WorkspaceEdit{Changes: changes}
	}

	docChanges := make([]protocol.DocumentChange, 0, len(uris))
	for _, u := range uris {
		list := editsByURI[u]
		elems := make([]protocol.TextDocumentEditElement, len(list))

		for i := range list {
			elems[i] = &list[i]
		}

		docChanges = append(docChanges, &protocol.TextDocumentEdit{
			TextDocument: protocol.OptionalVersionedTextDocumentIdentifier{
				TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: u},
				Version:                versions[u],
			},
			Edits: elems,
		})
	}

	return &protocol.WorkspaceEdit{DocumentChanges: docChanges}
}

func dedupSortEdits(list []protocol.TextEdit) []protocol.TextEdit {
	slices.SortFunc(list, func(a, b protocol.TextEdit) int {
		if a.Range.Start.Line != b.Range.Start.Line {
			if a.Range.Start.Line < b.Range.Start.Line {
				return -1
			}

			return 1
		}

		if a.Range.Start.Character < b.Range.Start.Character {
			return -1
		}

		if a.Range.Start.Character > b.Range.Start.Character {
			return 1
		}

		return 0
	})

	out := make([]protocol.TextEdit, 0, len(list))

	for _, e := range list {
		if len(out) > 0 && out[len(out)-1].Range == e.Range {
			continue
		}

		out = append(out, e)
	}

	return out
}

// methodHierarchyFiles returns every file in the polymorphic family of
// (rootFile, methodName): all ancestor interfaces/components declaring
// methodName (reached via extends/implements) and all transitive subtypes below
// them, expanded to a fixed point so sibling implementers and multi-interface
// diamonds are included together.
func (s *Server) methodHierarchyFiles(rootFile, methodName string) []string {
	res := s.getResolver()

	declaresMethod := func(path string) bool {
		for _, fn := range s.funcsForFile(cfpath.ToURI(path), path) {
			if !fn.Generated && strings.EqualFold(fn.Name, methodName) {
				return true
			}
		}

		return false
	}

	var (
		roots      = map[string]bool{}
		rootQueue  []string
		familySeen = map[string]bool{}
		family     []string
	)

	addRoot := func(path string) {
		key := strings.ToLower(path)
		if path == "" || roots[key] {
			return
		}

		roots[key] = true

		rootQueue = append(rootQueue, path)
	}

	addFamily := func(path string) {
		key := strings.ToLower(path)
		if path == "" || familySeen[key] {
			return
		}

		familySeen[key] = true

		family = append(family, path)
	}

	// Collect all ancestors declaring methodName starting from startFile.
	addDeclaringAncestors := func(startFile string) {
		seen := map[string]bool{strings.ToLower(startFile): true}
		pending := []string{startFile}

		for hops := 0; len(pending) > 0 && hops < 64; hops++ {
			cur := pending[0]
			pending = pending[1:]

			curURI := cfpath.ToURI(cur)
			if ext, _ := s.index.ExtendsForFile(curURI); ext != "" {
				if p := res.ComponentPath(ext, filepath.Dir(cur)); p != "" && !seen[strings.ToLower(p)] {
					seen[strings.ToLower(p)] = true
					pending = append(pending, p)

					if declaresMethod(p) {
						addRoot(p)
					}
				}
			}

			for _, iface := range s.index.ImplementsForFile(curURI) {
				if p := res.ComponentPath(iface, filepath.Dir(cur)); p != "" && !seen[strings.ToLower(p)] {
					seen[strings.ToLower(p)] = true
					pending = append(pending, p)

					if declaresMethod(p) {
						addRoot(p)
					}
				}
			}
		}
	}

	addRoot(rootFile)
	addDeclaringAncestors(rootFile)

	for len(rootQueue) > 0 {
		r := rootQueue[0]
		rootQueue = rootQueue[1:]

		addFamily(r)

		for _, sub := range s.collectTransitiveSubtypes(r, true) {
			if familySeen[strings.ToLower(sub)] {
				continue
			}

			addFamily(sub)

			if declaresMethod(sub) {
				addDeclaringAncestors(sub)
			}
		}
	}

	return family
}

// funcsForFile returns the function definitions for path, preferring the open
// editor buffer so unsaved declaration ranges are up to date.
func (s *Server) funcsForFile(fileURI uri.URI, path string) []*parser.FunctionDef {
	if content, ok := s.getDocument(fileURI); ok {
		// Parse the immutable buffer snapshot rather than reading
		// s.parseResults[fileURI], which is mutated under fileURI's docLock.
		pr := parser.Parse(fileURI, content)

		out := make([]*parser.FunctionDef, len(pr.Funcs))
		for i := range pr.Funcs {
			out[i] = &pr.Funcs[i]
		}

		return out
	}

	return s.getResolver().EnsureIndexed(path)
}

// renameFamilyBlocker refuses a rename whose family holds a file the rename
// must not edit: a bundled framework stub (a virtual file standing in for
// code the project does not own, whose methods the framework itself calls), or
// a file outside the workspace, whose callers the search of the workspace
// cannot see. The source file is the user's own request and is not asked,
// unless the request was made on a call: the user may not know where it leads.
func (s *Server) renameFamilyBlocker(family []string, t *crossFileRenameTarget) error {
	roots := confine.Roots(s.searchRoots()...)

	for _, path := range family {
		if t.called == nil && cfpath.SamePath(path, t.filePath) {
			continue
		}

		if frameworkapi.IsStub(path) {
			return fmt.Errorf("cannot rename '%s': it is, overrides or implements a method of framework code (%s)", t.name, filepath.Base(path))
		}

		if len(roots) == 0 {
			continue
		}

		if _, err := confine.Check(path, roots); err != nil {
			return fmt.Errorf("cannot rename '%s': it is declared in %s, outside the workspace, whose callers cannot all be updated", t.name, filepath.Base(path))
		}
	}

	return nil
}
