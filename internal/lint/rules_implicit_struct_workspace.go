package lint

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/resolve"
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
		ancestorInitVars(fc.Resolver, fc.ParseResult().Extends, fc.Path, out, visited, maxAncestorDepth)
	} else {
		maps.Copy(out, includerWrites(fc))
	}

	if parser.IndexFold(fc.Text(), "include") >= 0 {
		includeInitVars(fc.Resolver, includePathsOf(fc), fc.Path, out)
	}

	return out
}

// initFacts is what a file's own content says of the names it initializes,
// and which files to follow for more. A base component's are asked for once
// for each component extending it, so they are kept (contentFacts): MasaCMS
// parsed a few base components again for every bean.
type initFacts struct {
	names    []string // lowercased
	extends  string
	includes []string // the paths of its includes, as written
}

// initFactsOf is path's initFacts, its names worked out by collect.
func initFactsOf(res *resolve.Resolver, kind, path string, collect func(*FileContext) map[string]bool) (initFacts, bool) {
	content, err := res.FS.ReadFile(path)
	if err != nil {
		return initFacts{}, false
	}

	return contentFacts(res, kind, path, content, func() initFacts {
		fc := &FileContext{Path: path, Content: normalizeLineBreaks(content), Resolver: res}
		defer fc.Close()

		return initFacts{
			names:    cloneStrings(slices.Collect(maps.Keys(collect(fc)))),
			extends:  strings.Clone(fc.ParseResult().Extends),
			includes: cloneStrings(includePathsOf(fc)),
		}
	}), true
}

func includePathsOf(fc *FileContext) []string {
	sites := fc.ParseResult().IncludeSites()

	paths := make([]string, 0, len(sites))
	for i := range sites {
		paths = append(paths, sites[i].Path)
	}

	return paths
}

func addNames(dst map[string]bool, names []string) {
	for _, name := range names {
		dst[name] = true
	}
}

// ancestorInitVars adds to dst what the components the file at from extends
// initialize, up the chain, depth deep.
func ancestorInitVars(res *resolve.Resolver, extends, from string, dst, visited map[string]bool, depth int) {
	extends = strings.TrimSpace(extends)
	if depth == 0 || isBuiltinBaseComponent(extends) {
		return
	}

	parent := res.ComponentPath(extends, filepath.Dir(from))
	key := strings.ToLower(filepath.Clean(parent))

	if parent == "" || visited[key] {
		return
	}

	visited[key] = true

	facts, ok := initFactsOf(res, "ancestor", parent, collectComponentInitVars)
	if !ok {
		return
	}

	addNames(dst, facts.names)
	includeInitVars(res, facts.includes, parent, dst)
	ancestorInitVars(res, facts.extends, parent, dst, visited, depth-1)
}

// includeInitVars adds to dst the names the templates the file at from
// includes initialize, two levels of includes deep: a mixin's
// `VARIABLES.snippets = {...}` or `<cfset cache = {}>` initializes it for the
// file including it.
func includeInitVars(res *resolve.Resolver, includes []string, from string, dst map[string]bool) {
	visited := map[string]bool{strings.ToLower(filepath.Clean(from)): true}

	for _, raw := range includes {
		templateInitVars(res, raw, from, dst, visited, 2)
	}
}

func templateInitVars(res *resolve.Resolver, raw, from string, dst, visited map[string]bool, depth int) {
	inc := res.IncludePath(raw, from)
	key := strings.ToLower(filepath.Clean(inc))

	if inc == "" || visited[key] {
		return
	}

	visited[key] = true

	facts, ok := initFactsOf(res, "template", inc, collectTemplateInitVars)
	if !ok {
		return
	}

	addNames(dst, facts.names)

	if depth > 1 {
		for _, next := range facts.includes {
			templateInitVars(res, next, inc, dst, visited, depth-1)
		}
	}
}

// collectTemplateInitVars returns the names a template itself initializes.
func collectTemplateInitVars(fc *FileContext) map[string]bool {
	out := map[string]bool{}
	text := fc.Text()
	collectTagInitVars(text, out)

	pieces := tagFuncPieces(text)

	for _, r := range fc.Regions() {
		if r.Kind == parser.RegionScript && !strings.Contains(r.Text, "<cf") {
			pieces = append(pieces, codePiece{r.Text, r.Offset})
		}
	}

	for _, pc := range pieces {
		collectScopeAssigns(pc.text, out)
		collectBareAssigns(pc.text, out)
	}

	return out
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
