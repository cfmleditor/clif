package server

import (
	"context"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	routepkg "github.com/cfmleditor/clif/internal/route"
	"github.com/cfmleditor/clif/internal/vfs"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// unnamed stands for a name being typed, which no component has.
const unnamed = "clifUnnamed"

// maxNameLookback is how far back from a name what it is given to may be.
const maxNameLookback = 2048

// namedItems lists what the string at pos, whose byte column is char, can name
// to a framework or the ORM: a component by its file's name, or a layout.
func (s *Server) namedItems(content string, docURI uri.URI, pos protocol.Position, char int) []protocol.CompletionItem {
	at := parser.PositionToOffset(content, int(pos.Line), char)

	quote := openQuoteOnLine(content, at)
	if quote < 0 {
		return nil
	}

	reg, ok := parser.EnclosingRegion(content, at)
	if !ok || reg.Kind == parser.RegionSkip {
		return nil
	}

	regEnd := reg.Offset + len(reg.Text)

	winStart := max(reg.Offset, at-maxNameLookback)
	if winStart > reg.Offset {
		if nl := strings.LastIndexByte(reg.Text[:winStart-reg.Offset], '\n'); nl >= 0 {
			winStart = reg.Offset + nl + 1
		} else {
			winStart = reg.Offset
		}
	}

	winEnd := min(regEnd, at+maxNameLookback)
	if winEnd < regEnd {
		if nl := strings.IndexByte(reg.Text[winEnd-reg.Offset:], '\n'); nl >= 0 {
			winEnd += nl + 1
		} else {
			winEnd = regEnd
		}
	}

	before := reg.Text[winStart-reg.Offset : at-reg.Offset]

	layout := lex.IndexFold(before, "layout") >= 0 || lex.IndexFold(before, "view") >= 0
	if !parser.MayInject(before) && !layout {
		return nil
	}

	relAt := at - winStart
	window := reg.Text[winStart-reg.Offset : winEnd-reg.Offset]
	text := window[:relAt] + unnamed + window[relAt:]

	line := content[at:]
	if end := strings.IndexByte(line, '\n'); end >= 0 {
		line = line[:end]
	}

	if strings.IndexByte(line, content[quote]) < 0 {
		// Not closed yet, so neither is the call.
		text = window[:relAt] + unnamed + content[quote:quote+1] + " )" + window[relAt:]
	}

	file := cfpath.FromURI(string(docURI))

	if layout {
		if r := s.routeResolver(); r != nil {
			if names := r.LayoutNames(file, text, relAt); names != nil {
				return s.nameItems(names, content[quote+1:at], pos)
			}
		}
	}

	names := parser.InjectedNamesInRegion(text, 0, reg.Kind)
	for i := range names {
		if n := &names[i]; !n.Implied && n.Start <= relAt && relAt <= n.Start+len(n.Name) {
			return s.nameItems(s.namesOf(n, file, text), text[n.Start:relAt], pos)
		}
	}

	return nil
}

// openQuoteOnLine returns the byte offset of the unclosed string quote active
// at byte offset at on its line, or -1 if at is not inside a quoted string on
// that line.
func openQuoteOnLine(content string, at int) int {
	lineStart := 0
	if nl := strings.LastIndexByte(content[:at], '\n'); nl >= 0 {
		lineStart = nl + 1
	}

	quote := byte(0)
	quoteAt := -1

	for i := lineStart; i < at; i++ {
		c := content[i]
		if quote == 0 {
			// An apostrophe in text, `don't`, opens nothing: no string begins
			// right after a word.
			if c == '"' || c == '\'' && (i == lineStart || !lex.IsIdent(content[i-1])) {
				quote = c
				quoteAt = i
			}

			continue
		}

		if c == quote {
			if i+1 < at && content[i+1] == quote {
				i++

				continue
			}

			quote = 0
			quoteAt = -1
		}
	}

	return quoteAt
}

// nameItems are the items of names, each with its file, that match typed, what
// is before the cursor of the one being typed.
func (s *Server) nameItems(names map[string]string, typed string, pos protocol.Position) []protocol.CompletionItem {
	items := make([]protocol.CompletionItem, 0, len(names))
	from := protocol.Position{Line: pos.Line, Character: pos.Character - min(pos.Character, utf16Len(typed))}

	for _, name := range slices.Sorted(maps.Keys(names)) {
		if lex.IndexFold(name, typed) < 0 {
			continue
		}

		kind := protocol.CompletionItemKindClass
		if !cfpath.IsCFCFile(names[name]) {
			kind = protocol.CompletionItemKindFile
		}

		items = append(items, protocol.CompletionItem{
			Label: name, Kind: kind, Detail: optStr(s.shownPath(names[name])), SortText: optStr(SortProperties + name),
			TextEdit: &protocol.TextEdit{Range: protocol.Range{Start: from, End: pos}, NewText: name},
		})
	}

	return items
}

// namesOf is every name that could stand where n does, in the text of file,
// with the component it names.
func (s *Server) namesOf(n *parser.InjectedName, file, text string) map[string]string {
	res, dir := s.getResolver(), filepath.Dir(file)

	switch n.Kind {
	case parser.NameWireBox:
		return res.WireBoxIDs()
	case parser.NameBean:
		s.ensureBeansLoaded()

		return s.beanNames()
	case parser.NameProperty:
		s.ensureBeansLoaded()

		lookup := res.InjectionPropertyLookup(file)
		if lookup == nil {
			return nil
		}

		names := s.beanNames()
		maps.DeleteFunc(names, func(name, _ string) bool { return lookup(name, nil) == "" })

		return names
	case parser.NameModel, parser.NameAssociation:
		if !s.Routes.ControllerActions {
			return nil
		}

		names := map[string]string{}

		for _, u := range s.index.ComponentFiles() {
			path := cfpath.FromURI(string(u))

			name := componentBase(path)
			if name == "" || !inFolder(path, "models") || strings.EqualFold(name, "Model") || !cfpath.SamePath(res.ComponentPath(name, dir), path) {
				continue
			}

			if n.Kind == parser.NameAssociation {
				name = strings.ToLower(name[:1]) + name[1:]
				if open := strings.LastIndexByte(text[:n.Start], '('); open >= 0 && strings.EqualFold(identBeforeIndex(text, open), "hasMany") {
					name = routepkg.Pluralize(name)
				}
			}

			names[name] = path
		}

		return names
	case parser.NameEntity:
		names := map[string]string{}

		for _, name := range s.index.EntityNames() {
			if path, declared := res.Entity(name, dir); path != "" {
				names[s.entityAsWritten(name, path, declared)] = path
			}
		}

		return names
	case parser.NamePath:
	}

	return nil
}

// beanNames is the name of each bean DI/1 has, in the letters of its file's.
func (s *Server) beanNames() map[string]string {
	beans := s.index.Beans()
	names := make(map[string]string, len(beans))

	for key, path := range beans {
		// A namespace is clif's own, for beans that share a name.
		if bare, _, namespaced := strings.Cut(key, "@"); namespaced && beans[bare] == path {
			continue
		}

		base := componentBase(path)
		if strings.EqualFold(base, "Application") {
			continue
		}

		// One in model/ is userModel too, which nobody writes.
		if folder := strings.ToLower(filepath.Base(filepath.Dir(path))); len(key) > len(base) && !strings.HasSuffix(folder, "s") && strings.EqualFold(key, base+folder) {
			continue
		}

		if !lex.HasPrefixFold(key, base) {
			names[key] = path

			continue
		}

		// userService, for services/user.cfc.
		suffix := key[len(base):]
		if suffix != "" && suffix[0] != '@' {
			suffix = strings.ToUpper(suffix[:1]) + suffix[1:]
		}

		names[base+suffix] = path
	}

	return names
}

// entityAsWritten is name, an entity's in lowercase, as path writes it.
func (s *Server) entityAsWritten(name, path string, declared bool) string {
	if !declared {
		return componentBase(path)
	}

	if written := s.index.EntityWrittenName(cfpath.ToURI(path)); written != "" {
		return written
	}

	return name
}

// withNames is locs, the references to the component in file, and where it is
// named to a framework or the ORM. name is the component's own: a reference
// clif followed to the variable it is given to, `p = entityNew( "BlogPost" )`,
// gives way to where it is named.
func (s *Server) withNames(ctx context.Context, locs []protocol.Location, name, file string) []protocol.Location {
	if file == "" {
		return locs
	}

	return s.appendUses(ctx, locs, name, file, func(p, content string) [][2]int {
		if !parser.MayInject(content) {
			return nil
		}

		var at [][2]int

		names := parser.InjectedNames(content)
		for i := range names {
			n := &names[i]
			if n.Implied || !cfpath.SamePath(s.injectedFile(n, p), file) {
				continue
			}

			id, _, _ := strings.Cut(n.Name, "@")
			start := n.Start + strings.LastIndexByte(id, '.') + 1
			at = append(at, [2]int{start, n.Start + len(id)})
		}

		return at
	})
}

// layoutAt is the layout the cursor names, or "".
func (s *Server) layoutAt(content string, line, char int, docURI uri.URI) string {
	if lex.IndexFold(content, "layout") < 0 {
		return ""
	}

	r, at := s.routeResolver(), parser.PositionToOffset(content, line, char)
	if r == nil {
		return ""
	}

	for _, l := range r.Layouts(cfpath.FromURI(string(docURI)), content) {
		if l.Start <= at && at <= l.End {
			return l.Path
		}
	}

	return ""
}

// layoutReferences are the places that name the layout in file.
func (s *Server) layoutReferences(ctx context.Context, file string) []protocol.Location {
	releaseReadLoop(ctx)

	r := s.routeResolver()
	if r == nil {
		return nil
	}

	return s.appendUses(ctx, nil, "", file, func(p, content string) [][2]int {
		var at [][2]int

		for _, l := range r.Layouts(p, content) {
			if cfpath.SamePath(l.Path, file) {
				at = append(at, [2]int{l.Start, l.End})
			}
		}

		return at
	})
}

// appendUses adds to locs the uses of file that uses finds in each file of the
// workspace, its path and text, which locs does not have yet. One of locs on a
// line with a use, and not of name itself, is left out.
func (s *Server) appendUses(ctx context.Context, locs []protocol.Location, name, file string, uses func(p, content string) [][2]int) []protocol.Location {
	type place struct {
		uri uri.URI
		end protocol.Position
	}

	// By its end: `models.User` and the User of it are one place.
	have := make(map[place]bool, len(locs))
	for _, l := range locs {
		have[place{l.URI, l.Range.End}] = true
	}

	fsys := s.refsFS()

	for _, p := range cfpath.CollectCFML(fsys, s.searchRootsFor(file)) {
		if ctx.Err() != nil {
			return locs
		}

		content, err := vfs.ReadString(fsys, p)
		if err != nil {
			continue
		}

		content = lex.NormalizeLineBreaks(content)

		found := uses(p, content)
		if len(found) == 0 {
			continue
		}

		lines, docURI := parser.NewLineTable(content), cfpath.ToURI(p)
		used := make(map[uint32]bool, len(found))

		for _, at := range found {
			used[conv.Uint32(lines.LineOf(at[0]))] = true
		}

		locs = slices.DeleteFunc(locs, func(l protocol.Location) bool {
			if l.URI != docURI || !used[l.Range.Start.Line] {
				return false
			}

			line := int(l.Range.Start.Line)
			if strings.EqualFold(parser.WordAtPosition(content, line, byteCol(content, line, l.Range.Start.Character)), name) {
				return false
			}

			delete(have, place{l.URI, l.Range.End})

			return true
		})

		for _, at := range found {
			rng := offsetRange(content, lines, at[0], at[1])
			if key := (place{docURI, rng.End}); !have[key] {
				have[key] = true

				locs = append(locs, protocol.Location{URI: docURI, Range: rng})
			}
		}
	}

	return locs
}
