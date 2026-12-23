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

	processFile := func(filePath, content string) {
		filePath = filepath.Clean(filePath)
		if visited[filePath] {
			return
		}

		visited[filePath] = true

		fileURI := cfpath.ToURI(filePath)

		root := renameRoot(filePath, roots)
		editsByURI[fileURI] = s.componentRenameEdits(filePath, content, root, roots, plans)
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

	return strings.ReplaceAll(strings.TrimSuffix(rel, filepath.Ext(rel)), "/", ".")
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

func findComponentPathEdits(content, oldPath, newPath string) []protocol.TextEdit {
	var edits []protocol.TextEdit

	lines := parser.NewLineTable(content)
	add := func(start, end int) {
		edits = append(edits, protocol.TextEdit{Range: offsetRange(content, lines, start, end), NewText: newPath})
	}

	header, open, ok := parser.ComponentDeclarationSpan(content)
	if !ok {
		header, open = -1, -1
	}

	for _, reg := range parser.ClassifyRegions(content) {
		switch reg.Kind {
		case parser.RegionScript:
			componentTokens(reg.Text, reg.Offset, header, open, oldPath, add)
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

				componentTokens(tag.Text(), start, start, end, oldPath, add)
			}
		case parser.RegionSkip:
		}
	}

	return edits
}

type componentEdit func(int, int)

// Only tokens in a reference context qualify. String tokens remain opaque
// except when they are the actual argument or attribute being renamed.
func componentTokens(src string, base, header, open int, old string, add componentEdit) {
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
				componentOperand(src, rest, base, old, strings.EqualFold(t.Value, "new"), add)
			}
		case "createobject":
			if isComponentCreation(rest) {
				componentLiteral(&rest[3], base, old, false, add)
			}
		case "component", "extends", "implements":
			if base+t.Offset < header || base+t.Offset >= open || len(rest) < 2 || rest[0].Kind != parser.TokEquals || rest[1].Kind != parser.TokString {
				continue
			}

			if strings.EqualFold(t.Value, "component") && !lex.HasPrefixFold(src, "<cfinvoke") && !lex.HasPrefixFold(src, "<cfobject") {
				continue
			}

			componentLiteral(&rest[1], base, old, strings.EqualFold(t.Value, "implements"), add)
		}
	}
}

func isComponentCreation(rest []parser.Token) bool {
	return len(rest) >= 5 && rest[0].Kind == parser.TokLParen && rest[1].Kind == parser.TokString && strings.EqualFold(strings.Trim(rest[1].Value, "\"'"), "component") && rest[2].Kind == parser.TokComma && rest[3].Kind == parser.TokString && (rest[4].Kind == parser.TokRParen || rest[4].Kind == parser.TokComma)
}

func componentOperand(src string, tokens []parser.Token, base int, old string, constructor bool, add componentEdit) {
	if tokens[0].Kind == parser.TokString {
		if !constructor || (len(tokens) > 1 && tokens[1].Kind == parser.TokLParen) {
			componentLiteral(&tokens[0], base, old, false, add)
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
	if strings.EqualFold(src[start:end], old) {
		add(base+start, base+end)
	}
}

func componentLiteral(t *parser.Token, base int, old string, list bool, add componentEdit) {
	if len(t.Value) < 2 || t.Value[0] != t.Value[len(t.Value)-1] || (!list && strings.Contains(t.Value, ",")) {
		return
	}

	start := base + t.Offset + 1
	for part := range strings.SplitSeq(t.Value[1:len(t.Value)-1], ",") {
		value := strings.TrimSpace(part)
		if strings.EqualFold(value, old) {
			pos := start + strings.Index(part, value)
			add(pos, pos+len(value))
		}

		start += len(part) + 1
	}
}

func (s *Server) componentRenameEdits(filePath, content, root string, roots []string, plans []fileRenamePlan) []protocol.TextEdit {
	var edits []protocol.TextEdit

	for _, plan := range plans {
		if !plan.isCFC || plan.oldDotPath == "" || plan.newDotPath == "" || strings.EqualFold(plan.oldDotPath, plan.newDotPath) || parser.IndexFold(content, plan.oldDotPath) < 0 {
			continue
		}

		if root == "" || root != renameRoot(plan.oldPath, roots) || root != renameRoot(plan.newPath, roots) {
			continue
		}

		if resolved := s.getResolver().ComponentPath(plan.oldDotPath, filepath.Dir(filePath)); resolved != "" && !cfpath.SamePath(resolved, plan.oldPath) {
			continue
		}

		edits = append(edits, findComponentPathEdits(content, plan.oldDotPath, plan.newDotPath)...)
	}

	return edits
}
