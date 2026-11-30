package lint

import (
	"maps"
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// maxAncestorDepth bounds how far up the extends chain a component looks for
// the variables its ancestors initialize.
const maxAncestorDepth = 5

// workspaceInitVars returns the names initialized for fc by the rest of the
// workspace: what its ancestor components initialize (a parent's init()
// creating VARIABLES._config initializes it for the child's methods), what
// the templates it includes set, and, for a template, what the templates
// including it set. Needs the workspace resolver; nil without one.
func workspaceInitVars(fc *FileContext) map[string]bool {
	if fc.Resolver == nil || fc.Resolver.FS == nil {
		return nil
	}

	out := map[string]bool{}
	visited := map[string]bool{strings.ToLower(filepath.Clean(fc.Path)): true}

	if strings.EqualFold(filepath.Ext(fc.Path), ".cfc") {
		ancestorInitVars(fc, out, visited, maxAncestorDepth)
	} else {
		maps.Copy(out, includerWrites(fc))
	}

	includeInitVars(fc, out)

	return out
}

// ancestorInitVars adds to dst what the components fc extends initialize, up
// the chain, depth deep.
func ancestorInitVars(fc *FileContext, dst, visited map[string]bool, depth int) {
	ext := strings.TrimSpace(fc.ParseResult().Extends)
	if depth == 0 || isBuiltinBaseComponent(ext) {
		return
	}

	parent := fc.Resolver.ComponentPath(ext, filepath.Dir(fc.Path))
	key := strings.ToLower(filepath.Clean(parent))

	if parent == "" || visited[key] {
		return
	}

	visited[key] = true

	content, err := fc.Resolver.FS.ReadFile(parent)
	if err != nil {
		return
	}

	pfc := &FileContext{Path: parent, Content: normalizeLineBreaks(content), Resolver: fc.Resolver}
	defer pfc.Close()

	maps.Copy(dst, collectComponentInitVars(pfc))
	includeInitVars(pfc, dst)
	ancestorInitVars(pfc, dst, visited, depth-1)
}

// includeInitVars adds to dst the names the templates fc includes initialize,
// two levels of includes deep: a mixin's `VARIABLES.snippets = {...}` or
// `<cfset cache = {}>` initializes it for the file including it.
func includeInitVars(fc *FileContext, dst map[string]bool) {
	if parser.IndexFold(fc.Text(), "include") < 0 {
		return
	}

	visited := map[string]bool{strings.ToLower(filepath.Clean(fc.Path)): true}

	for _, site := range fc.ParseResult().IncludeSites() {
		templateInitVars(fc, site.Path, fc.Path, dst, visited, 2)
	}
}

func templateInitVars(fc *FileContext, raw, from string, dst, visited map[string]bool, depth int) {
	inc := fc.Resolver.IncludePath(raw, from)
	key := strings.ToLower(filepath.Clean(inc))

	if inc == "" || visited[key] {
		return
	}

	visited[key] = true

	content, err := fc.Resolver.FS.ReadFile(inc)
	if err != nil {
		return
	}

	ifc := &FileContext{Path: inc, Content: normalizeLineBreaks(content), Resolver: fc.Resolver}
	defer ifc.Close()

	text := ifc.Text()
	collectTagInitVars(text, dst)

	pieces := tagFuncPieces(text)
	for _, r := range parser.ClassifyRegions(text) {
		if r.Kind == parser.RegionScript && !strings.Contains(r.Text, "<cf") {
			pieces = append(pieces, codePiece{r.Text, r.Offset})
		}
	}

	for _, pc := range pieces {
		collectScopeAssigns(pc.text, dst)
		collectBareAssigns(pc.text, dst)
	}

	if depth > 1 {
		for _, site := range ifc.ParseResult().IncludeSites() {
			templateInitVars(fc, site.Path, inc, dst, visited, depth-1)
		}
	}
}

// collectBareAssigns records each name text assigns directly and unscoped
// (`x = ...`, `var x = ...`), which a template's code puts in the scope of
// whatever includes it.
func collectBareAssigns(text string, dst map[string]bool) {
	sc := parser.NewSourceScanner(text)

	var toks []parser.Token
	for t := sc.NextSkipComments(); t.Kind != parser.TokEOF; t = sc.NextSkipComments() {
		toks = append(toks, t)
	}

	for i := range toks {
		if toks[i].Kind != parser.TokIdent || (i > 0 && toks[i-1].Kind == parser.TokDot) {
			continue
		}

		low := strings.ToLower(toks[i].Value)
		if cfmlScopes[low] || (cfmlKeywords[low] && low != "var") {
			continue
		}

		if low == "var" {
			if tokAt(toks, i+1).Kind == parser.TokIdent && isDirectAssignLHS(toks, i+1) {
				dst[strings.ToLower(toks[i+1].Value)] = true
			}

			continue
		}

		if isDirectAssignLHS(toks, i) {
			dst[low] = true
		}
	}
}
