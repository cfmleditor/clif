package server

import (
	"context"
	"encoding/json/v2"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"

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
// Before the client renames or moves one or more .cfc/.cfm/.cfml files, we scan
// workspace CFML files and return a WorkspaceEdit updating:
//   - Component dot-path references: import, extends, implements, new,
//     createObject("component", ...), and component="..." attributes
//   - Template include paths: <cfinclude template="..."> and script include "..."
func (s *Server) handleWillRenameFiles(_ context.Context, rawParams []byte) (any, error) {
	var params protocol.RenameFilesParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, err
	}

	if len(params.Files) == 0 {
		return nil, nil
	}

	var plans []fileRenamePlan

	roots := s.searchRoots()
	moves := make(map[string]string)

	for _, f := range params.Files {
		oldPath := cfpath.FromURI(f.OldURI)

		newPath := cfpath.FromURI(f.NewURI)
		if oldPath == "" || newPath == "" || oldPath == newPath {
			continue
		}

		if !cfpath.IsCFMLFile(oldPath) && !cfpath.IsCFMLFile(newPath) {
			continue
		}

		plan := fileRenamePlan{
			oldPath: filepath.Clean(oldPath),
			newPath: filepath.Clean(newPath),
			isCFC:   strings.EqualFold(filepath.Ext(oldPath), ".cfc") && strings.EqualFold(filepath.Ext(newPath), ".cfc"),
		}
		if plan.isCFC {
			plan.oldDotPath = renamePackage(plan.oldPath, roots)
			plan.newDotPath = renamePackage(plan.newPath, roots)
		}

		moves[plan.oldPath] = plan.newPath
		plans = append(plans, plan)
	}

	if len(plans) == 0 {
		return nil, nil
	}

	editsByURI := make(map[uri.URI][]protocol.TextEdit)
	visited := make(map[string]bool)

	renames := newComponentRenames(plans, roots)

	processFile := func(filePath, content string) {
		filePath = filepath.Clean(filePath)
		if visited[filePath] {
			return
		}

		visited[filePath] = true

		fileURI := cfpath.ToURI(filePath)

		root := renameRoot(filePath, roots)
		editsByURI[fileURI] = s.componentRenameEdits(filePath, content, renames)
		editsByURI[fileURI] = append(editsByURI[fileURI], findIncludePathEdits(content, filePath, root, moves)...)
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
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil //nolint:nilerr // skip unreadable workspace entries
			}

			if d.IsDir() {
				name := d.Name()
				if strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" || name == "target" {
					return filepath.SkipDir
				}

				return nil
			}

			if !cfpath.IsCFMLFile(p) || visited[filepath.Clean(p)] {
				return nil
			}

			raw, readErr := (vfs.OS{}).ReadFileString(p)
			if readErr != nil {
				return nil //nolint:nilerr // skip unreadable file
			}

			processFile(p, lex.NormalizeLineBreaks(raw))

			return nil
		})
	}

	return s.buildFileRenameWorkspaceEdit(editsByURI), nil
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

func findIncludePathEdits(content, file, root string, moves map[string]string) []protocol.TextEdit {
	var edits []protocol.TextEdit

	links := parser.StaticIncludeLinks(content)
	if len(links) == 0 {
		return nil
	}

	var lineTab parser.LineTable

	for _, link := range links {
		updated := movedInclude(link.Path, file, root, moves)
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

// Resolve in the original tree, then express the destination relative to the
// caller's final directory. Each move in a batch applies exactly once.
func movedInclude(raw, file, root string, moves map[string]string) string {
	base := filepath.Dir(file)
	finalBase := base
	prefix := ""

	if strings.HasPrefix(raw, "/") {
		if root == "" {
			return ""
		}

		base, finalBase, prefix = root, root, "/"
	} else if dest, ok := moves[file]; ok {
		finalBase = filepath.Dir(dest)
	}

	target := filepath.Join(base, filepath.FromSlash(strings.TrimPrefix(raw, "/")))

	dest, ok := moves[target]
	if !ok {
		if base == finalBase {
			return ""
		}

		dest = target
	}

	if cfpath.SamePath(filepath.Join(finalBase, filepath.FromSlash(strings.TrimPrefix(raw, "/"))), dest) && base != finalBase {
		return ""
	}

	rel, err := filepath.Rel(finalBase, dest)
	if err != nil || (prefix != "" && strings.HasPrefix(filepath.ToSlash(rel), "../")) {
		return ""
	}

	return prefix + filepath.ToSlash(rel)
}

// findComponentPathEdits rewrites every component name content refers to that
// rename answers a new one for ("" leaves it).
func findComponentPathEdits(content string, rename func(name string) string) []protocol.TextEdit {
	var edits []protocol.TextEdit

	lines := parser.NewLineTable(content)
	add := func(name string, start int) {
		if updated := rename(name); updated != "" {
			edits = append(edits, protocol.TextEdit{Range: offsetRange(content, lines, start, start+len(name)), NewText: updated})
		}
	}

	header, open, ok := parser.ComponentDeclarationSpan(content)
	if !ok {
		header, open = -1, -1
	}

	for _, reg := range parser.ClassifyRegions(content) {
		switch reg.Kind {
		case parser.RegionScript:
			componentTokens(reg.Text, reg.Offset, header, open, add)
		case parser.RegionTag:
			for _, tag := range parser.CFTags(reg.Text, "cfcomponent", "cfinterface", "cfinvoke", "cfobject", "cfset", "cfreturn", "cfif", "cfelseif") {
				if tag.Close {
					continue
				}

				start := reg.Offset + tag.Start
				end := start

				switch tag.Name {
				case "cfcomponent", "cfinterface", "cfinvoke", "cfobject":
					end = reg.Offset + tag.End
				}

				componentTokens(tag.Text(), start, start, end, add)
			}
		case parser.RegionSkip:
		}
	}

	return edits
}

// componentEdit is given each component name referred to, and its offset.
type componentEdit func(name string, start int)

// Only tokens in a reference context qualify. String tokens remain opaque
// except when they are the actual argument or attribute being renamed.
func componentTokens(src string, base, header, open int, add componentEdit) {
	tokens := scanAllTokens(src)
	for i := range tokens {
		t := &tokens[i]
		if t.Kind != parser.TokIdent || (i > 0 && tokens[i-1].Kind == parser.TokDot) {
			continue
		}

		rest := tokens[i+1:]

		switch strings.ToLower(t.Value) {
		case "import", "new":
			if len(rest) > 0 {
				componentOperand(src, rest, base, strings.EqualFold(t.Value, "new"), add)
			}
		case "createobject":
			if isComponentCreation(rest) {
				componentLiteral(&rest[3], base, false, add)
			}
		case "component", "extends", "implements":
			if base+t.Offset < header || base+t.Offset >= open || len(rest) < 2 || rest[0].Kind != parser.TokEquals || rest[1].Kind != parser.TokString {
				continue
			}

			if strings.EqualFold(t.Value, "component") && !lex.HasPrefixFold(src, "<cfinvoke") && !lex.HasPrefixFold(src, "<cfobject") {
				continue
			}

			componentLiteral(&rest[1], base, strings.EqualFold(t.Value, "implements"), add)
		}
	}
}

func isComponentCreation(rest []parser.Token) bool {
	return len(rest) >= 5 && rest[0].Kind == parser.TokLParen && rest[1].Kind == parser.TokString && strings.EqualFold(strings.Trim(rest[1].Value, "\"'"), "component") && rest[2].Kind == parser.TokComma && rest[3].Kind == parser.TokString && (rest[4].Kind == parser.TokRParen || rest[4].Kind == parser.TokComma)
}

func componentOperand(src string, tokens []parser.Token, base int, constructor bool, add componentEdit) {
	if tokens[0].Kind == parser.TokString {
		if !constructor || (len(tokens) > 1 && tokens[1].Kind == parser.TokLParen) {
			componentLiteral(&tokens[0], base, false, add)
		}

		return
	}

	if tokens[0].Kind != parser.TokIdent {
		return
	}

	n := 1
	for n+1 < len(tokens) && tokens[n].Kind == parser.TokDot && tokens[n+1].Kind == parser.TokIdent {
		n += 2
	}

	if constructor && (n == len(tokens) || tokens[n].Kind != parser.TokLParen) {
		return
	}

	start, end := tokens[0].Offset, tokens[n-1].Offset+len(tokens[n-1].Value)
	add(src[start:end], base+start)
}

func componentLiteral(t *parser.Token, base int, list bool, add componentEdit) {
	if len(t.Value) < 2 || t.Value[0] != t.Value[len(t.Value)-1] || (!list && strings.Contains(t.Value, ",")) {
		return
	}

	start := base + t.Offset + 1
	for part := range strings.SplitSeq(t.Value[1:len(t.Value)-1], ",") {
		value := strings.TrimSpace(part)
		if value != "" {
			add(value, start+strings.Index(part, value))
		}

		start += len(part) + 1
	}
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
		if stays && !r.byName[strings.ToLower(name[strings.LastIndexByte(name, '.')+1:])] {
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

	relative := cfpath.SamePath(filepath.Join(dir, strings.ReplaceAll(name, ".", string(filepath.Separator)))+".cfc", target)

	if dest == target {
		// Only the caller moved: a name found from anywhere is still found.
		if !relative || cfpath.SamePath(resolve(name, newDir), target) {
			return ""
		}
	}

	if relative {
		if rel, ok := cfpath.Under(dest, newDir); ok {
			return dotted(rel)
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

	return renamePackage(dest, r.roots)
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

		if rel, ok := cfpath.Under(dest, above); ok {
			return strings.Join(segs[:k], ".") + "." + dotted(rel)
		}
	}

	return ""
}

// dotted is a component file's slash-separated path as a component name.
func dotted(rel string) string {
	return strings.ReplaceAll(strings.TrimSuffix(rel, filepath.Ext(rel)), "/", ".")
}
