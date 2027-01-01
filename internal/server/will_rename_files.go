package server

import (
	"context"
	"encoding/json/v2"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/vfs"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

type fileRenamePlan struct {
	oldPath    string
	newPath    string
	oldDotPath string
	newDotPath string
	isCFC      bool
}

// handleWillRenameFiles answers workspace/willRenameFiles (LSP 3.16/3.17).
//
// Before the client renames or moves .cfc/.cfm/.cfml files, or folders that hold
// them, we scan workspace CFML files and return a WorkspaceEdit updating:
//   - Component names, as parser.ComponentNames finds them
//   - Template paths: <cfinclude template="...">, script include "...", cfmodule
//   - Custom tag calls: <cf_layout>, <ui:layout>, cf_layout()
//   - WireBox ids and binder paths, DI/1 beans, Wheels models and ORM entities,
//     as parser.InjectedNames finds them
//   - Framework routes to a controller, and the views and layouts named by their path
func (s *Server) handleWillRenameFiles(_ context.Context, rawParams []byte) (any, error) {
	var params protocol.RenameFilesParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, err
	}

	if len(params.Files) == 0 {
		return nil, nil
	}

	roots := s.searchRoots()

	plans, moves := s.renamePlans(params.Files, roots)
	if len(plans) == 0 {
		return nil, nil
	}

	editsByURI := make(map[uri.URI][]protocol.TextEdit)
	visited := make(map[string]bool)

	renames := newComponentRenames(plans, roots)
	res := s.getResolver()
	tags := newTagRenames(plans)
	routes := s.newRouteMoves(plans)
	ids := &idMoves{srv: s, renames: renames}

	processFile := func(filePath, content string) {
		filePath = filepath.Clean(filePath)
		if visited[filePath] {
			return
		}

		visited[filePath] = true

		fileURI := cfpath.ToURI(filePath)

		root := renameRoot(filePath, roots)
		editsByURI[fileURI] = s.componentRenameEdits(filePath, content, renames)
		editsByURI[fileURI] = append(editsByURI[fileURI], findIncludePathEdits(content, filePath, []string{root, res.FindApplicationRoot(filepath.Dir(filePath))}, moves, res.IncludePath)...)
		editsByURI[fileURI] = append(editsByURI[fileURI], tags.edits(filePath, content, res)...)
		editsByURI[fileURI] = append(editsByURI[fileURI], ids.edits(filePath, content)...)
		editsByURI[fileURI] = append(editsByURI[fileURI], routes.edits(filePath, content)...)
	}

	// Scan open documents first (unsaved buffer contents win over disk).
	s.mu.RLock()

	openDocs := make(map[uri.URI]string, len(s.documents))
	maps.Copy(openDocs, s.documents)

	s.mu.RUnlock()

	for u, text := range openDocs {
		p := cfpath.FromURI(string(u))
		if p != "" && cfpath.IsCFMLFile(p) {
			processFile(p, text)
		}
	}

	// Scan remaining workspace CFML files on disk.
	fsys := s.FS
	if fsys == nil {
		fsys = vfs.OS{}
	}

	for _, p := range cfpath.CollectCFML(fsys, roots) {
		if visited[filepath.Clean(p)] {
			continue
		}

		if raw, err := vfs.ReadString(fsys, p); err == nil {
			processFile(p, lex.NormalizeLineBreaks(raw))
		}
	}

	tags.unresolved(editsByURI)
	routes.report()
	ids.report()

	return s.buildFileRenameWorkspaceEdit(editsByURI), nil
}

// renamePlans is what is to move: each file, and each CFML file in a folder.
func (s *Server) renamePlans(files []protocol.FileRename, roots []string) ([]fileRenamePlan, *pathMoves) {
	var plans []fileRenamePlan

	moves := &pathMoves{files: map[string]string{}}

	add := func(oldPath, newPath string) {
		plan := fileRenamePlan{oldPath: oldPath, newPath: newPath, isCFC: cfpath.IsCFCFile(oldPath) && cfpath.IsCFCFile(newPath)}
		if plan.isCFC {
			plan.oldDotPath = renamePackage(plan.oldPath, roots)
			plan.newDotPath = renamePackage(plan.newPath, roots)
		}

		moves.files[strings.ToLower(oldPath)] = newPath

		plans = append(plans, plan)
	}

	for _, f := range files {
		oldPath, newPath := cfpath.FromURI(f.OldURI), cfpath.FromURI(f.NewURI)
		if oldPath == "" || newPath == "" || oldPath == newPath {
			continue
		}

		oldPath, newPath = filepath.Clean(oldPath), filepath.Clean(newPath)

		if info, err := s.FS.Stat(oldPath); err == nil && info.IsDir() {
			held := cfpath.CollectCFML(s.FS, []string{oldPath})
			if len(held) > 0 {
				moves.dirs = append(moves.dirs, [2]string{oldPath, newPath})
			}

			for _, p := range held {
				if rel, ok := cfpath.Under(p, oldPath); ok {
					add(filepath.Clean(p), filepath.Join(newPath, filepath.FromSlash(rel)))
				}
			}

			continue
		}

		if cfpath.IsCFMLFile(oldPath) || cfpath.IsCFMLFile(newPath) {
			add(oldPath, newPath)
		}
	}

	return plans, moves
}

// pathMoves is where files and folders go.
type pathMoves struct {
	files map[string]string // by lowercased old path
	dirs  [][2]string       // old, new
}

// of is where path ends up, itself when it does not move.
func (m *pathMoves) of(path string) (dest string, moved bool) {
	if dest, ok := m.files[strings.ToLower(path)]; ok {
		return dest, true
	}

	// A file in a folder that moves goes with it, CFML or not.
	for _, d := range m.dirs {
		if rel, ok := cfpath.Under(path, d[0]); ok {
			return filepath.Join(d[1], filepath.FromSlash(rel)), true
		}
	}

	return path, false
}

func (s *Server) buildFileRenameWorkspaceEdit(editsByURI map[uri.URI][]protocol.TextEdit) *protocol.WorkspaceEdit {
	var uris []uri.URI

	for u, list := range editsByURI {
		if len(list) == 0 {
			continue
		}

		editsByURI[u] = dedupSortEdits(list)
		uris = append(uris, u)
	}

	if len(uris) == 0 {
		return nil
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

// Compute the package relative to the same innermost root that owns the edit.
func renamePackage(file string, roots []string) string {
	root := renameRoot(file, roots)
	if root == "" {
		return ""
	}

	rel, _ := cfpath.Under(file, root)

	return dotted(rel)
}

func renameRoot(file string, roots []string) string {
	var best string
	for _, root := range roots {
		if _, ok := cfpath.Under(file, root); ok && len(root) > len(best) {
			best = root
		}
	}

	return best
}

func findIncludePathEdits(content, file string, roots []string, moves *pathMoves, resolve func(raw, file string) string) []protocol.TextEdit {
	var edits []protocol.TextEdit

	links := parser.StaticIncludeLinks(content)
	if len(links) == 0 {
		return nil
	}

	var lineTab parser.LineTable

	for _, link := range links {
		updated := movedInclude(link.Path, file, roots, moves, resolve)
		if updated == "" || updated == link.Path {
			continue
		}

		if lineTab == nil {
			lineTab = parser.NewLineTable(content)
		}

		line, ok := lineTab.Line(content, int(link.Line))
		if !ok {
			continue
		}

		edits = append(edits, protocol.TextEdit{NewText: updated, Range: protocol.Range{
			Start: protocol.Position{Line: link.Line, Character: conv.Uint32(lex.UTF16Len(line[:link.Start]))},
			End:   protocol.Position{Line: link.Line, Character: conv.Uint32(lex.UTF16Len(line[:link.End]))},
		}})
	}

	return edits
}

// movedInclude is what the include of raw in file is to be written as after the
// moves, or "" to leave it. roots are the folders a `/` can stand for: the
// workspace root, then the application's. resolve finds a template as the tree
// stands before the moves; one it does not find is taken to be where raw says.
func movedInclude(raw, file string, roots []string, moves *pathMoves, resolve func(raw, file string) string) string {
	base := filepath.Dir(file)
	newFile, _ := moves.of(file)
	newBase := filepath.Dir(newFile)

	raw = strings.ReplaceAll(raw, "\\", "/")
	rooted := strings.HasPrefix(raw, "/")
	rel := filepath.FromSlash(strings.TrimPrefix(raw, "/"))
	beside := filepath.Join(base, rel)

	target := resolve(raw, file)

	switch {
	case target != "":
	case !rooted:
		target = beside
	case roots[0] == "":
		return ""
	default:
		target = filepath.Join(roots[0], rel)
	}

	dest, moved := moves.of(filepath.Clean(target))

	if !rooted && cfpath.SamePath(target, beside) {
		if base == newBase && !moved || base != newBase && cfpath.SamePath(filepath.Join(newBase, rel), dest) {
			return ""
		}

		updated, err := filepath.Rel(newBase, dest)
		if err != nil {
			return ""
		}

		updated = filepath.ToSlash(updated)
		if strings.HasPrefix(raw, "./") && !strings.HasPrefix(updated, ".") {
			return "./" + updated
		}

		return updated
	}

	if !moved {
		return ""
	}

	return movedTemplatePath(raw, target, dest, roots)
}

// movedTemplatePath rewrites as little of the end of raw, a path found from the
// root of the site or through a mapping, as says where target went, as
// renameUnderPrefix does a component's name. A mapping's own name is kept: when
// its folder is what moved, the mapping is what has to change.
func movedTemplatePath(raw, target, dest string, roots []string) string {
	segs := strings.Split(strings.TrimPrefix(raw, "/"), "/")
	above := target

	for k, seg := range slices.Backward(segs) {
		if !strings.EqualFold(filepath.Base(above), seg) {
			return ""
		}

		above = filepath.Dir(above)

		if k == 0 && !slices.Contains(roots, above) {
			return ""
		}

		if rel, ok := cfpath.Under(dest, above); ok {
			updated := strings.Join(append(segs[:k:k], rel), "/")
			if strings.HasPrefix(raw, "/") {
				return "/" + updated
			}

			return updated
		}
	}

	return ""
}

// findComponentPathEdits rewrites every component name content refers to that
// rename answers a new one for ("" leaves it).
func findComponentPathEdits(content string, rename func(name string) string) []protocol.TextEdit {
	var edits []protocol.TextEdit

	lines := parser.NewLineTable(content)

	for _, n := range parser.ComponentNames(content) {
		if updated := rename(n.Name); updated != "" && (lex.IsWordIdent(strings.ReplaceAll(updated, ".", "")) || quotedName(content, n.Start)) {
			edits = append(edits, protocol.TextEdit{Range: offsetRange(content, lines, n.Start, n.Start+len(n.Name)), NewText: updated})
		}
	}

	return edits
}

// quotedName reports whether the name at start is in a string, alone or in a
// list of them. Only there can it hold a `-`, as the name of a folder may:
// `new starter-app.User()` is a subtraction.
func quotedName(content string, start int) bool {
	before := strings.TrimRightFunc(content[:start], func(c rune) bool {
		return c == '.' || c == ',' || c == '-' || c == '/' || c == '_' || unicode.IsLetter(c) || unicode.IsDigit(c) || unicode.IsSpace(c)
	})

	return strings.HasSuffix(before, `"`) || strings.HasSuffix(before, "'")
}

// componentRenames is a set of component moves, as the references to them are
// looked up: by the file, and by the last segment of a name that could mean it.
type componentRenames struct {
	roots    []string
	byFile   map[string]*fileRenamePlan // by lowercased old path; every plan, not only components
	byName   map[string]bool            // the old base names, lowercased
	packages map[string]string          // lowercased old package to the old path
}

func newComponentRenames(plans []fileRenamePlan, roots []string) *componentRenames {
	r := &componentRenames{roots: roots, byFile: map[string]*fileRenamePlan{}, byName: map[string]bool{}, packages: map[string]string{}}

	for i := range plans {
		plan := &plans[i]
		r.byFile[strings.ToLower(plan.oldPath)] = plan

		if plan.isCFC {
			r.byName[strings.ToLower(componentBase(plan.oldPath))] = true

			if plan.oldDotPath != "" {
				r.packages[strings.ToLower(plan.oldDotPath)] = plan.oldPath
			}
		}
	}

	return r
}

func componentBase(file string) string {
	return strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
}

// componentRenameEdits rewrites the component names in a file that a move
// changes: those of a component that moved, however they are written (from the
// workspace root, beside the caller, or through a mapping), and in a file that
// moved, those that were found from the folder it was in.
func (s *Server) componentRenameEdits(filePath, content string, r *componentRenames) []protocol.TextEdit {
	dir := filepath.Dir(filePath)
	newDir := dir

	if plan := r.byFile[strings.ToLower(filePath)]; plan != nil {
		newDir = filepath.Dir(plan.newPath)
	}

	stays := cfpath.SamePath(dir, newDir)
	if stays && !r.mayName(content) {
		return nil
	}

	res := s.getResolver()
	answers := make(map[string]string)

	return findComponentPathEdits(content, func(name string) string {
		if stays && !r.byName[strings.ToLower(name[strings.LastIndexAny(name, "./")+1:])] {
			return ""
		}

		updated, ok := answers[name]
		if !ok {
			updated = r.rename(name, dir, newDir, res.ComponentPath)
			if strings.EqualFold(updated, name) {
				updated = ""
			}

			answers[name] = updated
		}

		return updated
	})
}

// mayName reports whether content holds the base name of any component moved.
func (r *componentRenames) mayName(content string) bool {
	// A folder's worth of names is quicker looked up name by name.
	if len(r.byName) > 16 {
		return true
	}

	for name := range r.byName {
		if parser.IndexFold(content, name) >= 0 {
			return true
		}
	}

	return false
}

// rename is what name, written in a file in dir that ends up in newDir, is to
// be written as after the move, or "" to leave it. resolve finds a component as
// the tree stands before the move.
func (r *componentRenames) rename(name, dir, newDir string, resolve func(name, dir string) string) string {
	target := resolve(name, dir)
	if target == "" {
		target = r.packages[strings.ToLower(name)]
	}

	if target == "" {
		return ""
	}

	target = filepath.Clean(target)
	dest := target

	if plan := r.byFile[strings.ToLower(target)]; plan != nil {
		if !plan.isCFC {
			return ""
		}

		dest = plan.newPath
	}

	if strings.Contains(name, "/") {
		return renameSlashed(name, target, dest, dir, newDir)
	}

	relative := cfpath.SamePath(filepath.Join(dir, strings.ReplaceAll(name, ".", string(filepath.Separator)))+".cfc", target)

	if dest == target {
		// Only the caller moved: a name found from anywhere is still found.
		if !relative || cfpath.SamePath(resolve(name, newDir), target) {
			return ""
		}
	}

	if relative {
		if updated := componentName(dest, newDir); updated != "" {
			return updated
		}
	} else if updated := renameUnderPrefix(name, target, dest); updated != "" {
		return updated
	}

	// Named from the workspace root, which finds it only for a caller in the
	// same one, and would drop an expression the name holds.
	root := renameRoot(dest, r.roots)
	if root == "" || root != renameRoot(filepath.Join(newDir, "x"), r.roots) || strings.Contains(name, "#") {
		return ""
	}

	return componentName(dest, root)
}

// renameSlashed is rename for a component named by a path, as CommandBox's
// commands are: `extends="../base"`.
func renameSlashed(name, target, dest, dir, newDir string) string {
	if !cfpath.SamePath(filepath.Join(dir, filepath.FromSlash(name))+".cfc", target) {
		return ""
	}

	rel, err := filepath.Rel(newDir, strings.TrimSuffix(dest, filepath.Ext(dest)))
	if err != nil {
		return ""
	}

	rel = filepath.ToSlash(rel)
	if !strings.HasPrefix(rel, "../") && (strings.HasPrefix(name, "./") || !strings.Contains(rel, "/")) {
		return "./" + rel
	}

	return rel
}

// componentName is file named from the folder dir, "" when no dotted name can
// say where it is: outside dir, or in a folder with a dot in its name.
func componentName(file, dir string) string {
	rel, ok := cfpath.Under(file, dir)
	if !ok || strings.Contains(strings.TrimSuffix(rel, filepath.Ext(rel)), ".") {
		return ""
	}

	return dotted(rel)
}

// renameUnderPrefix rewrites as little of the end of name as says where target
// went: `acme.models.User`, with acme a mapping, keeps the acme that names a
// folder still above it. It is "" when no part of name can stay.
func renameUnderPrefix(name, target, dest string) string {
	segs := strings.Split(name, ".")
	above := strings.TrimSuffix(target, filepath.Ext(target))

	for k := len(segs) - 1; k > 0; k-- {
		if !strings.EqualFold(filepath.Base(above), segs[k]) {
			return ""
		}

		above = filepath.Dir(above)

		if rel := componentName(dest, above); rel != "" {
			return strings.Join(segs[:k], ".") + "." + rel
		}
	}

	return ""
}

// dotted is a component file's slash-separated path as a component name.
func dotted(rel string) string {
	return strings.ReplaceAll(strings.TrimSuffix(rel, filepath.Ext(rel)), "/", ".")
}
