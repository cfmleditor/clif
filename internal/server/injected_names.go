package server

import (
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	routepkg "github.com/cfmleditor/clif/internal/route"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// injectedNameAt is the component the cursor names to WireBox, `inject=
// "UserService"`, or "" where it names none there is.
func (s *Server) injectedNameAt(content string, line, char int, docURI uri.URI) string {
	text := parser.LineTextAt(content, line)
	if !strings.ContainsAny(text, `"'@`) || lex.IndexFold(text, "inject") < 0 && lex.IndexFold(text, "getInstance") < 0 &&
		lex.IndexFold(text, "getModel") < 0 && lex.IndexFold(text, "mapPath") < 0 && lex.IndexFold(text, "map") < 0 {
		return ""
	}

	at := parser.PositionToOffset(content, line, char)

	for _, n := range parser.InjectedNames(content) {
		if n.Implied || at < n.Start || at > n.Start+len(n.Name) {
			continue
		}

		if s.getResolver().ComponentPath(n.Name, filepath.Dir(cfpath.FromURI(string(docURI)))) != "" {
			return n.Name
		}

		return ""
	}

	return ""
}

// moduleMapping starts a path a module's binder maps from its own folder.
const moduleMapping = "#moduleMapping#."

// injectedRenameEdits rewrites the ids WireBox finds a component that moves
// by, which are its file's name, and the paths a binder maps to it.
func (s *Server) injectedRenameEdits(file, content string, r *componentRenames) []protocol.TextEdit {
	if len(r.byName) == 0 || !r.mayName(content) {
		return nil
	}

	var (
		edits []protocol.TextEdit
		lines parser.LineTable
		res   = s.getResolver()
		dir   = filepath.Dir(file)
	)

	for _, n := range parser.InjectedNames(content) {
		name, start := n.Name, n.Start
		if n.Path && lex.HasPrefixFold(name, moduleMapping) {
			name, start = name[len(moduleMapping):], start+len(moduleMapping)
		}

		id, namespace, _ := strings.Cut(name, "@")
		if !r.byName[strings.ToLower(id[strings.LastIndexAny(id, "./")+1:])] || !n.Path && res.MappedID(name) {
			continue
		}

		target := res.ComponentPath(name, dir)

		plan := r.byFile[strings.ToLower(filepath.Clean(target))]
		if target == "" || plan == nil || !plan.isCFC {
			continue
		}

		var moved string

		if n.Path || strings.ContainsAny(id, "./") {
			moved = routepkg.MovedName(id, plan.oldPath, plan.newPath)
		} else {
			// Its id is its name, whatever folder it is in.
			moved = routepkg.MovedName(id, plan.oldPath, filepath.Join(filepath.Dir(plan.oldPath), filepath.Base(plan.newPath)))
		}

		if moved == "" {
			continue
		}

		if namespace != "" {
			moved += "@" + namespace
		}

		if lines == nil {
			lines = parser.NewLineTable(content)
		}

		end := start + len(name)
		if n.Implied {
			end, moved = start, `="`+moved+`"`
		}

		edits = append(edits, protocol.TextEdit{Range: offsetRange(content, lines, start, end), NewText: moved})
	}

	return edits
}
