package server

import (
	"path/filepath"
	"slices"
	"strings"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/resolve"
)

// tagRenames is the custom tags a rename of files renames.
type tagRenames struct {
	names  map[string]string // new name, by the template's old path in lower case
	called map[string]bool   // those paths a call was found to run, by old name in lower case
	unsure []tagEdit         // calls of an old name that no template was found for
}

type tagEdit struct {
	file uri.URI
	name string // the old name, in lower case
	edit protocol.TextEdit
}

// newTagRenames is the renames of each template renamed in the folder it is
// in. One that moves keeps its name: whether it is still found is for the
// custom tag folders to say.
func newTagRenames(plans []fileRenamePlan) *tagRenames {
	names := map[string]string{}

	for i := range plans {
		plan := &plans[i]
		name := componentBase(plan.newPath)

		if !plan.isCFC && cfpath.SamePath(filepath.Dir(plan.oldPath), filepath.Dir(plan.newPath)) && name != componentBase(plan.oldPath) && lex.IsWordIdent(name) {
			names[strings.ToLower(plan.oldPath)] = name
		}
	}

	return &tagRenames{names: names, called: map[string]bool{}}
}

// edits renames the custom tags content calls whose templates are renamed:
// <cf_layout>, its closing tag, <ui:layout>, cf_layout() and
// <cfmodule name="site.layout">. A call no template is found for waits for the
// other files to say whether its name is that tag's (unresolved).
func (t *tagRenames) edits(file, content string, r *resolve.Resolver) []protocol.TextEdit {
	called := false

	for path := range t.names {
		if called = parser.IndexFold(content, componentBase(path)) >= 0; called {
			break
		}
	}

	if !called {
		return nil
	}

	var edits []protocol.TextEdit

	lines := parser.NewLineTable(content)
	calls := parser.CustomTagCalls(content, r.CustomTagPrefixes())

	for i := range slices.Backward(calls) {
		call := &calls[i]
		if call.Kind == parser.CustomTagModuleTemplate || call.Dynamic {
			continue
		}

		target := r.CustomTagTemplate(call, file)
		if target == "" {
			if name := t.only(call.Name); name != "" && call.Kind == parser.CustomTagUnderscore {
				t.unsure = append(t.unsure, tagEdit{
					file: cfpath.ToURI(file), name: strings.ToLower(call.Name),
					edit: protocol.TextEdit{Range: offsetRange(content, lines, call.Start, call.End), NewText: name},
				})
			}

			continue
		}

		base := componentBase(target)
		name := t.names[strings.ToLower(filepath.Clean(target))]
		start := call.End - len(base)

		if name != "" && start >= call.Start && strings.EqualFold(content[start:call.End], base) {
			t.called[strings.ToLower(base)] = true

			edits = append(edits, protocol.TextEdit{Range: offsetRange(content, lines, start, call.End), NewText: name})
		}
	}

	return edits
}

// only is the new name of the one renamed template called name, or "".
func (t *tagRenames) only(name string) string {
	var found string

	for path, to := range t.names {
		if strings.EqualFold(componentBase(path), name) {
			if found != "" {
				return ""
			}

			found = to
		}
	}

	return found
}

// unresolved adds the calls whose template was not found, of a name that is a
// renamed tag's by what other files call: a module that runs under another
// application than the one its folder is in, as Masa's do under its admin's,
// finds its tags there.
func (t *tagRenames) unresolved(edits map[uri.URI][]protocol.TextEdit) {
	for i := range t.unsure {
		if u := &t.unsure[i]; t.called[u.name] {
			edits[u.file] = append(edits[u.file], u.edit)
		}
	}
}
