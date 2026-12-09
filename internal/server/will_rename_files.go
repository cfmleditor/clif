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
			plan.oldDotPath = s.fileToPackage(plan.oldPath)
			plan.newDotPath = s.fileToPackage(plan.newPath)
		}

		plans = append(plans, plan)
	}

	if len(plans) == 0 {
		return nil, nil
	}

	roots := s.searchRoots()
	editsByURI := make(map[uri.URI][]protocol.TextEdit)
	visited := make(map[string]bool)

	processFile := func(filePath, content string) {
		filePath = filepath.Clean(filePath)
		if visited[filePath] {
			return
		}

		visited[filePath] = true

		fileURI := cfpath.ToURI(filePath)

		for _, plan := range plans {
			if plan.isCFC && plan.oldDotPath != "" && plan.newDotPath != "" && !strings.EqualFold(plan.oldDotPath, plan.newDotPath) {
				editsByURI[fileURI] = append(editsByURI[fileURI], findComponentPathEdits(content, plan.oldDotPath, plan.newDotPath)...)
			}

			editsByURI[fileURI] = append(editsByURI[fileURI], findIncludePathEdits(content, filePath, roots, plan.oldPath, plan.newPath)...)
		}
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

			b, readErr := (vfs.OS{}).ReadFile(p)
			if readErr != nil {
				return nil //nolint:nilerr // skip unreadable file
			}

			processFile(p, lex.NormalizeLineBreaks(string(b)))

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

// findComponentPathEdits finds all references to oldDotPath in import, extends,
// implements, new, createObject("component", ...), and component="..." forms,
// returning TextEdits replacing only the dot-path span with newDotPath.
func findComponentPathEdits(content, oldDotPath, newDotPath string) []protocol.TextEdit {
	lines := strings.Split(content, "\n")
	edits := make([]protocol.TextEdit, 0, 4)

	for lineIdx, line := range lines {
		// 1. Attribute forms: extends="...", implements="...", component="..."
		for _, attr := range []string{"extends", "implements", "component"} {
			edits = append(edits, replaceAttrDotPath(line, lineIdx, attr, oldDotPath, newDotPath)...)
		}

		// 2. Script `import old.Dot.Path;` or `import "old.Dot.Path";`
		edits = append(edits, replaceImportDotPath(line, lineIdx, oldDotPath, newDotPath)...)

		// 3. `new old.Dot.Path(` or `new "old.Dot.Path"(`
		edits = append(edits, replaceNewDotPath(line, lineIdx, oldDotPath, newDotPath)...)

		// 4. `createObject("component", "old.Dot.Path")`
		edits = append(edits, replaceCreateObjectDotPath(line, lineIdx, oldDotPath, newDotPath)...)
	}

	return edits
}

func makeLineEdit(line string, lineIdx, startByte, endByte int, replacement string) protocol.TextEdit {
	return protocol.TextEdit{
		Range: protocol.Range{
			Start: protocol.Position{Line: conv.Uint32(lineIdx), Character: conv.Uint32(lex.UTF16Len(line[:startByte]))},
			End:   protocol.Position{Line: conv.Uint32(lineIdx), Character: conv.Uint32(lex.UTF16Len(line[:endByte]))},
		},
		NewText: replacement,
	}
}

func replaceAttrDotPath(line string, lineIdx int, attr, oldDotPath, newDotPath string) []protocol.TextEdit {
	var out []protocol.TextEdit

	lower := strings.ToLower(line)
	pos := 0

	for pos < len(lower) {
		idx := strings.Index(lower[pos:], attr)
		if idx < 0 {
			break
		}

		abs := pos + idx
		pos = abs + len(attr)

		if abs > 0 && lex.IsIdent(line[abs-1]) {
			continue
		}

		if pos < len(line) && lex.IsIdent(line[pos]) {
			continue
		}

		j := lex.SkipSpace(line, pos)
		if j >= len(line) || line[j] != '=' {
			continue
		}

		j = lex.SkipSpace(line, j+1)
		if j >= len(line) || (line[j] != '"' && line[j] != '\'') {
			continue
		}

		q := line[j]
		valStart := j + 1

		valEnd := strings.IndexByte(line[valStart:], q)
		if valEnd < 0 {
			continue
		}

		valEnd += valStart
		val := line[valStart:valEnd]

		// `implements` can be a comma-separated list of dot-paths.
		if attr == "implements" && strings.ContainsRune(val, ',') {
			segStart := valStart
			for segStart < valEnd {
				comma := strings.IndexByte(line[segStart:valEnd], ',')

				segEnd := valEnd
				if comma >= 0 {
					segEnd = segStart + comma
				}

				trimmedStart := segStart
				for trimmedStart < segEnd && (line[trimmedStart] == ' ' || line[trimmedStart] == '\t') {
					trimmedStart++
				}

				trimmedEnd := segEnd
				for trimmedEnd > trimmedStart && (line[trimmedEnd-1] == ' ' || line[trimmedEnd-1] == '\t') {
					trimmedEnd--
				}

				if strings.EqualFold(line[trimmedStart:trimmedEnd], oldDotPath) {
					out = append(out, makeLineEdit(line, lineIdx, trimmedStart, trimmedEnd, newDotPath))
				}

				segStart = segEnd + 1
			}

			continue
		}

		if strings.EqualFold(strings.TrimSpace(val), oldDotPath) {
			out = append(out, makeLineEdit(line, lineIdx, valStart, valEnd, newDotPath))
		}
	}

	return out
}

func replaceImportDotPath(line string, lineIdx int, oldDotPath, newDotPath string) []protocol.TextEdit {
	trimmed := strings.TrimSpace(line)
	if !lex.HasPrefixFold(trimmed, "import ") && !lex.HasPrefixFold(trimmed, "import\t") {
		return nil
	}

	impIdx := strings.Index(strings.ToLower(line), "import")
	if impIdx < 0 {
		return nil
	}

	j := lex.SkipSpace(line, impIdx+len("import"))
	if j >= len(line) {
		return nil
	}

	if line[j] == '"' || line[j] == '\'' {
		q := line[j]
		valStart := j + 1

		valEnd := strings.IndexByte(line[valStart:], q)
		if valEnd < 0 {
			return nil
		}

		valEnd += valStart
		if strings.EqualFold(line[valStart:valEnd], oldDotPath) {
			return []protocol.TextEdit{makeLineEdit(line, lineIdx, valStart, valEnd, newDotPath)}
		}

		return nil
	}

	valStart := j

	valEnd := valStart
	for valEnd < len(line) && (lex.IsIdent(line[valEnd]) || line[valEnd] == '.') {
		valEnd++
	}

	if strings.EqualFold(line[valStart:valEnd], oldDotPath) {
		return []protocol.TextEdit{makeLineEdit(line, lineIdx, valStart, valEnd, newDotPath)}
	}

	return nil
}

func replaceNewDotPath(line string, lineIdx int, oldDotPath, newDotPath string) []protocol.TextEdit {
	var out []protocol.TextEdit

	lower := strings.ToLower(line)
	pos := 0

	for pos < len(lower) {
		idx := strings.Index(lower[pos:], "new")
		if idx < 0 {
			break
		}

		abs := pos + idx
		pos = abs + 3

		if abs > 0 && (lex.IsIdent(line[abs-1]) || line[abs-1] == '.') {
			continue
		}

		if pos >= len(line) || (line[pos] != ' ' && line[pos] != '\t') {
			continue
		}

		j := lex.SkipSpace(line, pos)
		if j >= len(line) {
			break
		}

		if line[j] == '"' || line[j] == '\'' {
			q := line[j]
			valStart := j + 1

			valEnd := strings.IndexByte(line[valStart:], q)
			if valEnd < 0 {
				continue
			}

			valEnd += valStart
			if strings.EqualFold(line[valStart:valEnd], oldDotPath) {
				out = append(out, makeLineEdit(line, lineIdx, valStart, valEnd, newDotPath))
			}

			continue
		}

		valStart := j

		valEnd := valStart
		for valEnd < len(line) && (lex.IsIdent(line[valEnd]) || line[valEnd] == '.') {
			valEnd++
		}

		next := lex.SkipSpace(line, valEnd)
		if next < len(line) && line[next] == '(' && strings.EqualFold(line[valStart:valEnd], oldDotPath) {
			out = append(out, makeLineEdit(line, lineIdx, valStart, valEnd, newDotPath))
		}
	}

	return out
}

func replaceCreateObjectDotPath(line string, lineIdx int, oldDotPath, newDotPath string) []protocol.TextEdit {
	var out []protocol.TextEdit

	lower := strings.ToLower(line)
	pos := 0

	for pos < len(lower) {
		idx := strings.Index(lower[pos:], "createobject")
		if idx < 0 {
			break
		}

		abs := pos + idx
		pos = abs + len("createobject")

		if abs > 0 && lex.IsIdent(line[abs-1]) {
			continue
		}

		j := lex.SkipSpace(line, pos)
		if j >= len(line) || line[j] != '(' {
			continue
		}

		j = lex.SkipSpace(line, j+1)
		if j >= len(line) || (line[j] != '"' && line[j] != '\'') {
			continue
		}

		q1 := line[j]
		a1Start := j + 1

		a1End := strings.IndexByte(line[a1Start:], q1)
		if a1End < 0 {
			continue
		}

		a1End += a1Start
		if !strings.EqualFold(line[a1Start:a1End], "component") {
			continue
		}

		k := lex.SkipSpace(line, a1End+1)
		if k >= len(line) || line[k] != ',' {
			continue
		}

		k = lex.SkipSpace(line, k+1)
		if k >= len(line) || (line[k] != '"' && line[k] != '\'') {
			continue
		}

		q2 := line[k]
		a2Start := k + 1

		a2End := strings.IndexByte(line[a2Start:], q2)
		if a2End < 0 {
			continue
		}

		a2End += a2Start
		if strings.EqualFold(line[a2Start:a2End], oldDotPath) {
			out = append(out, makeLineEdit(line, lineIdx, a2Start, a2End, newDotPath))
		}
	}

	return out
}

// findIncludePathEdits finds <cfinclude template="..."> and script `include "..."`
// references in content that resolve to oldPath and rewrites them to newPath.
func findIncludePathEdits(content, currentFile string, roots []string, oldPath, newPath string) []protocol.TextEdit {
	var edits []protocol.TextEdit

	lines := strings.Split(content, "\n")
	currentDir := filepath.Dir(currentFile)

	for lineIdx, line := range lines {
		edits = append(edits, scanCFIncludeLineEdits(line, lineIdx, currentDir, roots, oldPath, newPath)...)
		if edit, ok := scanScriptIncludeLineEdit(line, lineIdx, currentDir, roots, oldPath, newPath); ok {
			edits = append(edits, edit)
		}
	}

	return edits
}

func rewriteIncludeTarget(raw, currentDir string, roots []string, oldPath, newPath string) (string, bool) {
	if raw == "" || strings.ContainsRune(raw, '#') {
		return "", false
	}

	if after, ok := strings.CutPrefix(raw, "/"); ok {
		rel := after
		for _, r := range roots {
			cand := filepath.Clean(filepath.Join(r, filepath.FromSlash(rel)))
			if strings.EqualFold(cand, oldPath) {
				updated, err := filepath.Rel(r, newPath)
				if err != nil {
					return "", false
				}

				return "/" + filepath.ToSlash(updated), true
			}
		}

		return "", false
	}

	cand := filepath.Clean(filepath.Join(currentDir, filepath.FromSlash(raw)))
	if !strings.EqualFold(cand, oldPath) {
		return "", false
	}

	updated, err := filepath.Rel(currentDir, newPath)
	if err != nil {
		return "", false
	}

	return filepath.ToSlash(updated), true
}

func scanCFIncludeLineEdits(line string, lineIdx int, currentDir string, roots []string, oldPath, newPath string) []protocol.TextEdit {
	var edits []protocol.TextEdit

	lower := strings.ToLower(line)
	pos := 0

	for pos < len(lower) {
		idx := strings.Index(lower[pos:], "<cfinclude")
		if idx < 0 {
			break
		}

		abs := pos + idx
		pos = abs + len("<cfinclude")
		gt := strings.IndexByte(line[pos:], '>')

		tagEnd := len(line)
		if gt >= 0 {
			tagEnd = pos + gt
		}

		if s, e, ok := findQuotedTagAttr(line, pos, tagEnd, "template"); ok {
			if updated, changed := rewriteIncludeTarget(line[s:e], currentDir, roots, oldPath, newPath); changed {
				edits = append(edits, makeLineEdit(line, lineIdx, s, e, updated))
			}
		}
	}

	return edits
}

func scanScriptIncludeLineEdit(line string, lineIdx int, currentDir string, roots []string, oldPath, newPath string) (protocol.TextEdit, bool) {
	trimmed := strings.TrimSpace(line)
	if !lex.HasPrefixFold(trimmed, "include ") && !lex.HasPrefixFold(trimmed, "include\t") {
		return protocol.TextEdit{}, false
	}

	incIdx := strings.Index(strings.ToLower(line), "include")

	j := lex.SkipSpace(line, incIdx+len("include"))
	if j >= len(line) || (line[j] != '"' && line[j] != '\'') {
		return protocol.TextEdit{}, false
	}

	q := line[j]
	valStart := j + 1

	relEnd := strings.IndexByte(line[valStart:], q)
	if relEnd < 0 {
		return protocol.TextEdit{}, false
	}

	valEnd := valStart + relEnd

	updated, changed := rewriteIncludeTarget(line[valStart:valEnd], currentDir, roots, oldPath, newPath)
	if !changed {
		return protocol.TextEdit{}, false
	}

	return makeLineEdit(line, lineIdx, valStart, valEnd, updated), true
}

func findQuotedTagAttr(line string, from, to int, attrName string) (valStart, valEnd int, ok bool) {
	lower := strings.ToLower(line[from:to])
	want := strings.ToLower(attrName)

	pos := 0
	for pos < len(lower) {
		idx := strings.Index(lower[pos:], want)
		if idx < 0 {
			return 0, 0, false
		}

		abs := from + pos + idx
		pos += idx + len(want)

		if abs > from && lex.IsIdent(line[abs-1]) {
			continue
		}

		if abs+len(want) < to && lex.IsIdent(line[abs+len(want)]) {
			continue
		}

		j := lex.SkipSpace(line, abs+len(want))
		if j >= to || line[j] != '=' {
			continue
		}

		j = lex.SkipSpace(line, j+1)
		if j >= to || (line[j] != '"' && line[j] != '\'') {
			continue
		}

		q := line[j]
		valStart := j + 1

		relEnd := strings.IndexByte(line[valStart:to], q)
		if relEnd < 0 {
			continue
		}

		return valStart, valStart + relEnd, true
	}

	return 0, 0, false
}
