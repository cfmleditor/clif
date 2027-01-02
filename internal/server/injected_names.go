package server

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/resolve"
	routepkg "github.com/cfmleditor/clif/internal/route"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// moduleMapping starts a path a module's binder maps from its own folder.
const moduleMapping = "#moduleMapping#."

// wordLetters are what an entity's name in HQL is made of.
const wordLetters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_"

// injectedFile is the component n, named in file, is, or "" where there is
// none or nothing reads the name so there.
func (s *Server) injectedFile(n *parser.InjectedName, file string) string {
	if n.Kind == parser.NameBean || n.Kind == parser.NameProperty {
		s.ensureBeansLoaded()
	}

	res, dir := s.getResolver(), filepath.Dir(file)

	switch n.Kind {
	case parser.NameWireBox, parser.NamePath:
		name := n.Name
		if n.Kind == parser.NamePath && lex.HasPrefixFold(name, moduleMapping) {
			name = name[len(moduleMapping):]
		}

		return res.ComponentPath(name, dir)
	case parser.NameBean:
		return res.BeanLookup(n.Name)
	case parser.NameProperty:
		if lookup := res.InjectionPropertyLookup(file); lookup != nil {
			return lookup(n.Name, nil)
		}
	case parser.NameModel, parser.NameAssociation:
		if !s.Routes.ControllerActions {
			return ""
		}

		name := n.Name
		if n.Kind == parser.NameAssociation {
			name = resolve.AssociatedModel(name)
		}

		if path := res.ComponentPath(name, dir); inFolder(path, "models") {
			return path
		}
	case parser.NameEntity:
		path, _ := res.Entity(n.Name, dir)

		return path
	}

	return ""
}

// injectedAt is the component the cursor names to a framework, `inject=
// "UserService"`, and its file, or "" where it names none there is.
func (s *Server) injectedAt(content string, line, char int, docURI uri.URI) (n parser.InjectedName, path string) {
	at := parser.PositionToOffset(content, line, char)

	reg, ok := parser.EnclosingRegion(content, at)
	if !ok || reg.Kind == parser.RegionSkip {
		return n, ""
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

	window := reg.Text[winStart-reg.Offset : winEnd-reg.Offset]
	if !parser.MayInject(window) {
		return n, ""
	}

	for _, n := range parser.InjectedNamesInRegion(window, winStart, reg.Kind) {
		if n.Implied || at < n.Start || at > n.Start+len(n.Name) {
			continue
		}

		if path := s.injectedFile(&n, cfpath.FromURI(string(docURI))); path != "" {
			return n, path
		}
	}

	return n, ""
}

func (s *Server) injectedFileAt(content string, line, char int, docURI uri.URI) string {
	_, path := s.injectedAt(content, line, char, docURI)

	return path
}

// injectedNameAt is the name at the cursor that WireBox reads, which
// ComponentPath does too.
func (s *Server) injectedNameAt(content string, line, char int, docURI uri.URI) string {
	n, path := s.injectedAt(content, line, char, docURI)
	if path == "" || n.Kind != parser.NameWireBox && n.Kind != parser.NamePath || lex.HasPrefixFold(n.Name, moduleMapping) {
		return ""
	}

	return n.Name
}

// idMoves changes the names frameworks and the ORM find a component that moves
// by, which are its file's.
type idMoves struct {
	srv     *Server
	renames *componentRenames

	properties []string // where DI/1 injects one by a property's name
	queries    []string // where HQL may name an entity
	models     []string // the Wheels models renamed, by their new name
}

func (m *idMoves) edits(file, content string) []protocol.TextEdit {
	r := m.renames
	if len(r.byName) == 0 {
		return nil
	}

	if plan := r.byFile[strings.ToLower(filepath.Clean(file))]; plan != nil && m.srv.Routes.ControllerActions && inFolder(file, "models") &&
		plan.isCFC && !strings.EqualFold(componentBase(plan.oldPath), componentBase(plan.newPath)) {
		m.models = append(m.models, componentBase(plan.newPath))
	}

	if !parser.MayInject(content) && lex.IndexFold(content, "ormExecuteQuery") < 0 {
		return nil
	}

	var (
		edits []protocol.TextEdit
		lines = parser.NewLineTable(content)
	)

	place := func(at int) string {
		return fmt.Sprintf("%s/%s:%d", filepath.Base(filepath.Dir(file)), filepath.Base(file), lines.LineOf(at)+1)
	}

	names := parser.InjectedNames(content)
	for i := range names {
		n := &names[i]

		plan := m.plan(n, file)
		if plan == nil {
			continue
		}

		if n.Kind == parser.NameProperty {
			if beanID(n.Name, plan) != "" {
				m.properties = append(m.properties, place(n.Start))
			}

			continue
		}

		for _, e := range m.renamed(n, plan, content) {
			edits = append(edits, protocol.TextEdit{Range: offsetRange(content, lines, e.Start, e.End), NewText: e.Text})
		}
	}

	m.inQueries(content, place)

	return edits
}

// plan is the move of the component n names, or nil.
func (m *idMoves) plan(n *parser.InjectedName, file string) *fileRenamePlan {
	path := m.srv.injectedFile(n, file)
	if path == "" {
		return nil
	}

	if plan := m.renames.byFile[strings.ToLower(filepath.Clean(path))]; plan != nil && plan.isCFC {
		return plan
	}

	return nil
}

// renamed are the edits for n to name the component where plan puts it.
func (m *idMoves) renamed(n *parser.InjectedName, plan *fileRenamePlan, content string) []routepkg.Edit {
	name, start := n.Name, n.Start
	if n.Kind == parser.NamePath && lex.HasPrefixFold(name, moduleMapping) {
		name, start = name[len(moduleMapping):], start+len(moduleMapping)
	}

	id, namespace, _ := strings.Cut(name, "@")
	res := m.srv.getResolver()
	moved := ""

	switch {
	case n.Kind == parser.NameBean:
		moved = beanID(name, plan)
	case n.Kind == parser.NameAssociation:
		// The association keeps its name, which its methods have.
		to := baseMoved(resolve.AssociatedModel(name), plan)
		if to == "" {
			return nil
		}

		// Multi-positional calls like `hasMany("posts", "authorId")` cannot
		// accept a named `, modelName="..."` argument without mixing positional
		// and named arguments.
		if !n.Alone && isPositionalAssociation(content, start) {
			return nil
		}

		edits := []routepkg.Edit{{Start: start + len(name) + 1, End: start + len(name) + 1, Text: `, modelName="` + to + `"`}}
		if n.Alone {
			edits = append(edits, routepkg.Edit{Start: start - 1, End: start - 1, Text: "name="})
		}

		return edits
	case n.Kind == parser.NameEntity:
		if _, declared := res.Entity(name, filepath.Dir(plan.oldPath)); !declared {
			moved = baseMoved(name, plan)
		}
	case n.Kind == parser.NameWireBox && res.MappedID(name):
	case n.Kind == parser.NamePath || strings.ContainsAny(id, "./"):
		moved = routepkg.MovedName(id, plan.oldPath, plan.newPath)
	default:
		moved = baseMoved(id, plan)
	}

	if moved == "" {
		return nil
	}

	if namespace != "" {
		moved += "@" + namespace
	}

	end := start + len(name)
	if n.Implied {
		end, moved = start, `="`+moved+`"`
	}

	return []routepkg.Edit{{Start: start, End: end, Text: moved}}
}

// baseMoved is id, the name of plan's file, as its new one has it: whatever
// folder either is in.
func baseMoved(id string, plan *fileRenamePlan) string {
	return routepkg.MovedName(id, plan.oldPath, filepath.Join(filepath.Dir(plan.oldPath), filepath.Base(plan.newPath)))
}

// isPositionalAssociation reports whether the quoted association name starting
// at start (inside its opening quote) is the first positional argument rather
// than a named argument (`name="..."`).
func isPositionalAssociation(content string, start int) bool {
	i := start - 2 // before the opening quote
	for i >= 0 && (content[i] == ' ' || content[i] == '\t' || content[i] == '\r' || content[i] == '\n') {
		i--
	}

	return i >= 0 && content[i] == '('
}

// beanID is the name DI/1 has for plan's file once it moves, id being the one
// it has: its name, or that and its folder's, userService for services/user.cfc.
func beanID(id string, plan *fileRenamePlan) string {
	base := componentBase(plan.oldPath)
	if !lex.HasPrefixFold(id, base) {
		return ""
	}

	suffix := id[len(base):]
	if suffix != "" && !strings.EqualFold(suffix, strings.TrimSuffix(strings.ToLower(filepath.Base(filepath.Dir(plan.oldPath))), "s")) {
		return ""
	}

	if moved := baseMoved(id[:len(base)], plan); moved != "" {
		return moved + suffix
	}

	return ""
}

// inQueries notes the HQL that may name an entity that is renamed.
func (m *idMoves) inQueries(content string, place func(int) string) {
	for from := 0; ; {
		at := lex.IndexFold(content[from:], "ormExecuteQuery")
		if at < 0 {
			return
		}

		at += from
		from = at + len("ormExecuteQuery")

		open := lex.SkipSpace(content, from)
		if open >= len(content) || content[open] != '(' {
			continue
		}

		query := lex.SkipSpace(content, open+1)

		end := query
		if query < len(content) && (content[query] == '"' || content[query] == '\'') {
			end = parser.SkipOpaque(content, query)
		}

		for word := range strings.FieldsFuncSeq(content[query:max(query, end)], func(c rune) bool { return !strings.ContainsRune(wordLetters, c) }) {
			if m.entityMoves(word) {
				m.queries = append(m.queries, place(query))

				break
			}
		}
	}
}

// entityMoves reports whether name is that of an entity called after a file
// that is renamed.
func (m *idMoves) entityMoves(name string) bool {
	if !m.renames.byName[strings.ToLower(name)] {
		return false
	}

	declared, all := m.srv.index.EntityChoices(name)

	return slices.ContainsFunc(all[len(declared):], func(u uri.URI) bool {
		plan := m.renames.byFile[strings.ToLower(filepath.Clean(cfpath.FromURI(string(u))))]

		return plan != nil && baseMoved(name, plan) != ""
	})
}

// report says what the user has to see to.
func (m *idMoves) report() {
	var say []string

	if len(m.properties) > 0 {
		say = append(say, "It is injected by the name of a property, which was not changed, at "+somePlaces(m.properties)+".")
	}

	if len(m.queries) > 0 {
		say = append(say, "HQL that may name it was not changed, at "+somePlaces(m.queries)+".")
	}

	if len(m.models) > 0 {
		slices.Sort(m.models)
		say = append(say, "Wheels works out the table and the foreign keys of "+strings.Join(m.models, ", ")+
			" from the model's new name: set them in its config() where the database keeps the old ones.")
	}

	if len(say) > 0 {
		m.srv.notifyWarning(context.Background(), strings.Join(say, " "))
	}
}

// somePlaces is the first of places, and how many more there are.
func somePlaces(places []string) string {
	const most = 5

	slices.Sort(places)
	places = slices.Compact(places)

	if len(places) > most {
		return fmt.Sprintf("%s and %d more", strings.Join(places[:most], ", "), len(places)-most)
	}

	return strings.Join(places, ", ")
}
