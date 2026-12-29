package server

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/refs"
)

// Uses of a method or a property that name it without calling or reading it by
// its own spelling: `<cfinvoke method="save">`, `invoke( o, "save" )`,
// `o[ "save" ]()`, a method passed as a value. The search for calls does not
// see them, so a cross-file rename looks for them itself, and refuses, saying
// where, when one cannot be followed.

// renameNamedCalls adds the edits for every <cfinvoke> of name on one of
// family's components, and refuses a use by name that it cannot follow.
func (s *Server) renameNamedCalls(name, newName string, family []string, edits map[uri.URI][]protocol.TextEdit) error {
	for _, file := range cfpath.CollectCFML(s.refsFS(), s.searchRootsFor(family...)) {
		ef := s.entryFile(file)
		if ef == nil || lex.IndexFold(ef.text, name) < 0 {
			continue
		}

		n := namedRename{srv: s, name: name, family: family, file: file, text: ef}

		for _, r := range parser.ClassifyRegions(ef.text) {
			var err error

			switch r.Kind {
			case parser.RegionScript:
				err = n.code(r.Text, r.Offset)
			case parser.RegionTag:
				err = n.tags(r.Text, r.Offset)
			case parser.RegionSkip:
			}

			if err != nil {
				return err
			}
		}

		for _, rng := range n.found {
			u := cfpath.ToURI(file)
			edits[u] = append(edits[u], protocol.TextEdit{Range: rng, NewText: newName})
		}
	}

	return nil
}

// namedRename looks through one file for the uses by name of a method.
type namedRename struct {
	srv    *Server
	name   string
	family []string
	file   string
	text   *entryFile
	found  []protocol.Range
}

func (n *namedRename) inFamily(path string) bool {
	return slices.ContainsFunc(n.family, func(f string) bool { return cfpath.SamePath(f, path) })
}

func (n *namedRename) refuse(at int, why string) error {
	line := strings.Count(n.text.text[:at], "\n") + 1

	return fmt.Errorf("cannot safely rename '%s': %s at %s:%d", n.name, why, filepath.Base(n.file), line)
}

// code refuses a use by name in script, or in the expressions of a tag. base is
// where text stands in the file.
func (n *namedRename) code(text string, base int) error {
	if at, why := namedUse(text, n.name, n.inFamily(n.file)); why != "" {
		return n.refuse(base+at, why)
	}

	return nil
}

func (n *namedRename) tags(text string, base int) error {
	pos := 0

	for _, tag := range parser.CFTags(text) {
		if tag.Start > pos {
			if err := n.markup(text[pos:tag.Start], base+pos); err != nil {
				return err
			}
		}

		pos = max(pos, tag.End)

		if tag.Close {
			continue
		}

		var err error
		if tag.Name == "cfinvoke" {
			err = n.invoke(&tag, base+tag.Start)
		} else {
			err = n.code(tag.Text(), base+tag.Start)
		}

		if err != nil {
			return err
		}
	}

	return n.markup(text[min(pos, len(text)):], base+pos)
}

// markup refuses a use by name in the #expr# of the page between two tags.
func (n *namedRename) markup(text string, base int) (err error) {
	refs.MarkupHashes(text, func(from, to int) bool {
		err = n.code(text[from:to], base+from)

		return err == nil
	})

	return err
}

// invoke finds the method's name in a <cfinvoke> of it.
func (n *namedRename) invoke(tag *parser.CFTag, start int) error {
	from, to, ok := findTagAttrValue(tag.Text(), 0, len(tag.Text()), "method")
	if !ok || !strings.EqualFold(tag.Text()[from:to], n.name) {
		return nil
	}

	// Without a component it is a function of the page's own.
	target := n.file

	if component, given := tag.Attr("component"); given {
		if target = n.srv.getResolver().ComponentPath(component, filepath.Dir(n.file)); target == "" {
			return n.refuse(start, "a <cfinvoke> of it on a component that cannot be resolved")
		}
	}

	if !n.inFamily(target) {
		return nil
	}

	rng, placed := n.text.spanRange(start+from, n.name)
	if !placed {
		return n.refuse(start, "a <cfinvoke> of it that could not be placed")
	}

	n.found = append(n.found, rng)

	return nil
}

// namedUse finds the first use of the method name in code that names it other
// than by calling it: invoke( o, "name" ), cfinvoke( method = "name" ), o[ "name" ](), and, in a component
// that has the method, this.name or variables.name as a value. why is "" when
// there is none.
func namedUse(code, name string, own bool) (at int, why string) {
	type frame struct {
		call string // the function called, lowercased, or "" for any other bracket
		arg  int
	}

	var (
		stack  []frame
		win    [4]parser.Token // the last tokens read, the newest last
		invoke bool            // in the attributes of `invoke component="A" method="name";`
	)

	sc := parser.NewSourceScanner(code)

	for {
		t := sc.NextSkipComments()
		prev, before, first := win[3], win[2], win[1]

		// `[ "name" ] (`: what was read last closes it.
		if t.Kind == parser.TokLParen && prev.Kind == parser.TokRBracket && first.Kind == parser.TokLBracket && isStringOf(before, name) {
			return before.Offset, "a call of it by name"
		}

		// `this.name` and anything but a call or an assignment after it.
		if own && t.Kind != parser.TokLParen && t.Kind != parser.TokEquals && prev.Kind == parser.TokIdent && strings.EqualFold(prev.Value, name) &&
			before.Kind == parser.TokDot && first.Kind == parser.TokIdent && win[0].Kind != parser.TokDot &&
			(strings.EqualFold(first.Value, "this") || strings.EqualFold(first.Value, "variables")) {
			return prev.Offset, "it is used as a value"
		}

		switch t.Kind {
		case parser.TokEOF:
			return 0, ""
		case parser.TokIdent:
			invoke = invoke || prev.Kind == parser.TokIdent && strings.EqualFold(prev.Value, "invoke") && before.Kind != parser.TokDot
		case parser.TokSemicolon:
			invoke = false
		case parser.TokLParen:
			f := frame{}
			if prev.Kind == parser.TokIdent && before.Kind != parser.TokDot {
				f.call = strings.ToLower(prev.Value)
			}

			stack = append(stack, f)
		case parser.TokLBracket, parser.TokLBrace:
			stack = append(stack, frame{})
		case parser.TokRParen, parser.TokRBracket, parser.TokRBrace:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case parser.TokComma:
			if len(stack) > 0 {
				stack[len(stack)-1].arg++
			}
		case parser.TokString:
			var in frame
			if len(stack) > 0 {
				in = stack[len(stack)-1]
			}

			method := prev.Kind == parser.TokEquals && strings.EqualFold(before.Value, "method") && (invoke || in.call == "cfinvoke")
			if (method || in.call == "invoke" && in.arg == 1) && isStringOf(t, name) {
				return t.Offset, "a call of it by name"
			}
		default:
		}

		copy(win[:], win[1:])
		win[3] = t
	}
}

// isStringOf reports whether t is a string literal that is exactly name.
func isStringOf(t parser.Token, name string) bool {
	return t.Kind == parser.TokString && len(t.Value) == len(name)+2 && strings.EqualFold(t.Value[1:len(t.Value)-1], name)
}

// propertyOccurrences are the places content reads or writes the property name:
// `variables.name`, `this.name`, and a bare `name` where no local variable or
// argument of the function is called that.
func (s *Server) propertyOccurrences(docURI uri.URI, content, name string) []parser.VarOccurrence {
	spans := s.functionSpansOfDoc(docURI, content)
	shadows := functionsShadowingVar(s.documentVars(docURI, content), content, spans, parser.NewLineTable(content), name)

	occs := parser.FindVariableOccurrences(content, name, parser.ScopeVariables, nil, spans, shadows, false)

	return append(occs, parser.FindVariableOccurrences(content, name, parser.ScopeThis, nil, spans, shadows, false)...)
}

// propertyOccurrencesFromSnapshot is propertyOccurrences over an immutable
// text snapshot without touching s.parseResults[otherURI], safe when the caller
// does not hold that document's lock.
func propertyOccurrencesFromSnapshot(filePath, content, name string) []parser.VarOccurrence {
	pr := parser.ParseWithOptions(cfpath.ToURI(filePath), content, &parser.ParseOptions{Shallow: true, KeepVars: true})
	spans := pr.FunctionSpans()
	shadows := functionsShadowingVar(withProperties(pr, content), content, spans, pr.LineTable(), name)

	occs := parser.FindVariableOccurrences(content, name, parser.ScopeVariables, nil, spans, shadows, false)

	return append(occs, parser.FindVariableOccurrences(content, name, parser.ScopeThis, nil, spans, shadows, false)...)
}

// propertyRenameBlocker refuses to rename a property used where the rename does
// not reach: read by name, in the tags of its component, or in a component that
// shares its variables scope through extends.
func (s *Server) propertyRenameBlocker(docURI uri.URI, t *crossFileRenameTarget, newName string) error {
	if err := s.propertyNameTaken(docURI, t, newName); err != nil {
		return err
	}

	needle := "." + t.name

	for _, r := range parser.ClassifyRegions(t.content) {
		if r.Kind == parser.RegionTag {
			if lex.IndexFold(r.Text, needle) >= 0 {
				return fmt.Errorf("cannot safely rename property '%s': referenced inside tag markup", t.name)
			}

			continue
		}

		if r.Kind != parser.RegionScript {
			continue
		}

		sc := parser.NewSourceScanner(r.Text)

		var prev2, prev1 parser.Token

		for cur := sc.NextSkipComments(); cur.Kind != parser.TokEOF; cur = sc.NextSkipComments() {
			if isStringOf(cur, t.name) && prev1.Kind == parser.TokLBracket && prev2.Kind == parser.TokIdent &&
				(strings.EqualFold(prev2.Value, "this") || strings.EqualFold(prev2.Value, "variables")) {
				line := strings.Count(t.content[:r.Offset+cur.Offset], "\n") + 1

				return fmt.Errorf("cannot safely rename property '%s': it is read by name at line %d", t.name, line)
			}

			prev2, prev1 = prev1, cur
		}
	}

	res := s.getResolver()
	related := s.collectTransitiveSubtypes(t.filePath, false)
	seen := map[string]bool{strings.ToLower(t.filePath): true}

	for cur := t.filePath; len(seen) < 64; {
		parent, _ := s.index.ExtendsForFile(cfpath.ToURI(cur))
		if parent == "" {
			break
		}

		cur = res.ComponentPath(parent, filepath.Dir(cur))
		if cur == "" || seen[strings.ToLower(cur)] {
			break
		}

		seen[strings.ToLower(cur)] = true

		related = append(related, cur)
	}

	for _, path := range related {
		ef := s.entryFile(path)
		if ef == nil || lex.IndexFold(ef.text, t.name) < 0 {
			continue
		}

		if len(propertyOccurrencesFromSnapshot(path, ef.text, t.name)) > 0 {
			return fmt.Errorf("cannot safely rename property '%s': %s, related by extends, uses it too", t.name, filepath.Base(path))
		}
	}

	return nil
}

// propertyNameTaken refuses a new name the component already gives a variable,
// or that a function reading the property bare has as a local or an argument:
// what it read would be that.
func (s *Server) propertyNameTaken(docURI uri.URI, t *crossFileRenameTarget, newName string) error {
	if strings.EqualFold(t.name, newName) {
		return nil
	}

	if len(s.propertyOccurrences(docURI, t.content, newName)) > 0 {
		return fmt.Errorf("cannot safely rename property '%s': the component already uses '%s'", t.name, newName)
	}

	taken := functionsShadowingVar(s.documentVars(docURI, t.content), t.content, s.functionSpansOfDoc(docURI, t.content), parser.NewLineTable(t.content), newName)

	for _, o := range s.propertyOccurrences(docURI, t.content, t.name) {
		if o.Start > 0 && t.content[o.Start-1] == '.' {
			continue
		}

		for i := range taken {
			if o.Start >= taken[i].Start && o.End <= taken[i].End {
				return fmt.Errorf("cannot safely rename property '%s': %s() has a '%s' of its own", t.name, taken[i].Name, newName)
			}
		}
	}

	return nil
}
