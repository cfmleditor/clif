package lint

import (
	"hash/maphash"
	"path/filepath"
	"strings"
	"sync"

	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/resolve"
)

// maxIncluderDepth bounds how far up the include chain a template looks for
// the names its includers set: the includer, its includer, and one more.
const maxIncluderDepth = 3

// callerWrites returns, as writes at each call, every name a custom tag
// the template calls sets in its caller (`<cfset caller.document = doc>` in
// the tag's template). The tag runs at the call, so a read after it is
// established. Needs the workspace resolver to find the tag's template.
func callerWrites(fc *FileContext) []identUse {
	if fc.Resolver == nil || fc.Resolver.FS == nil {
		return nil
	}

	src := fc.Text()
	if !strings.Contains(src, ":") && parser.IndexFold(src, "cf_") < 0 && parser.IndexFold(src, "cfmodule") < 0 {
		return nil
	}

	var out []identUse

	names := map[string][]string{}

	calls := parser.CustomTagCalls(src, fc.Resolver.CustomTagPrefixes())
	for i := range calls {
		call := &calls[i]

		tpl := fc.Resolver.CustomTagTemplate(call, fc.Path)
		if tpl == "" {
			continue
		}

		key := strings.ToLower(filepath.Clean(tpl))

		set, seen := names[key]
		if !seen {
			if content, err := fc.Resolver.FS.ReadFile(tpl); err == nil {
				set = templateNames(fc.Resolver, "caller", tpl, content, func() []string {
					return callerWritesIn(tpl, string(content))
				})
			}

			names[key] = set
		}

		for _, n := range set {
			out = append(out, identUse{name: n, offset: call.Start})
		}
	}

	return out
}

// callerWritesIn returns the names a custom tag's template sets in its
// caller's scope: `caller.x = ...` or `caller.x.y = ...` in script or a
// <cfset>, `caller["x"] = ...`, and a tag binding `caller.x`
// (`<cfparam name="caller.x">`, `<cfsavecontent variable="caller.x">`).
func callerWritesIn(path, text string) []string {
	var out []string

	add := func(name string) {
		if name != "" && !strings.ContainsAny(name, "#") {
			out = append(out, name)
		}
	}

	scan := func(code string) {
		toks := sourceTokens(code)

		for i := range toks {
			if toks[i].Kind != parser.TokIdent || !strings.EqualFold(toks[i].Value, "caller") || (i > 0 && toks[i-1].Kind == parser.TokDot) {
				continue
			}

			switch {
			case tokAt(toks, i+1).Kind == parser.TokDot && tokAt(toks, i+2).Kind == parser.TokIdent && isAssignLHS(toks, i+2):
				add(toks[i+2].Value)
			case tokAt(toks, i+1).Kind == parser.TokLBracket && tokAt(toks, i+2).Kind == parser.TokString &&
				tokAt(toks, i+3).Kind == parser.TokRBracket && isAssignLHS(toks, i):
				add(unquoteCFMLString(toks[i+2].Value))
			}
		}
	}

	for _, r := range classifyRegions(path, text) {
		if r.Kind == parser.RegionScript {
			scan(r.Text)

			continue
		}

		for _, tag := range parser.CFTags(r.Text) {
			if tag.Close {
				continue
			}

			if tag.Name == "cfset" {
				if txt := tag.Text(); len(txt) > len("cfset")+2 {
					scan(txt[len("cfset")+1 : len(txt)-1])
				}

				continue
			}

			attrs := scriptTagOutputAttrs[tag.Name]
			if tag.Name == "cfparam" {
				attrs = map[string]bool{"name": true}
			}

			for attr := range attrs {
				val, ok := tag.Attr(attr)
				if !ok {
					continue
				}

				if rest, found := cutPrefixFold(strings.TrimSpace(val), "caller."); found {
					root, _, _ := strings.Cut(rest, ".")
					add(root)
				}
			}
		}
	}

	return out
}

// fileIncludedWrites returns, as writes at each include, every name a
// template this one includes sets: `<cfinclude template="inc.cfm">` runs
// inc.cfm here, so what it assigns is established after the include. The
// included template's own includes and custom tags count too, two levels
// down. Needs the workspace resolver to find the template.
func fileIncludedWrites(fc *FileContext) []identUse {
	if fc.Resolver == nil || fc.Resolver.FS == nil || parser.IndexFold(fc.Text(), "include") < 0 {
		return nil
	}

	var out []identUse

	visited := map[string]bool{strings.ToLower(filepath.Clean(fc.Path)): true}

	for _, site := range fc.ParseResult().IncludeSites() {
		for _, n := range includedWrites(fc, site.Path, fc.Path, visited, 2) {
			out = append(out, identUse{name: n, offset: site.Offset})
		}
	}

	return out
}

// includedWrites returns the names the template raw (as an include in from
// names it) sets, with those of the templates it includes, depth deep.
func includedWrites(fc *FileContext, raw, from string, visited map[string]bool, depth int) []string {
	inc := fc.Resolver.IncludePath(raw, from)
	if inc == "" {
		return nil
	}

	key := strings.ToLower(filepath.Clean(inc))
	if visited[key] {
		return nil
	}

	visited[key] = true

	content, err := fc.Resolver.FS.ReadFile(inc)
	if err != nil {
		return nil
	}

	ifc := &FileContext{Path: inc, Content: normalizeLineBreaks(content), Resolver: fc.Resolver}
	defer ifc.Close()

	a := analyzeCFMScope(ifc)
	extra := callerWrites(ifc)

	out := make([]string, 0, len(a.bareWrites)+len(extra))
	for _, w := range a.bareWrites {
		out = append(out, w.name)
	}

	for _, w := range extra {
		out = append(out, w.name)
	}

	if depth > 1 {
		for _, site := range ifc.ParseResult().IncludeSites() {
			out = append(out, includedWrites(fc, site.Path, inc, visited, depth-1)...)
		}
	}

	return out
}

// includerWrites returns the lowercased names the templates including this
// one set, up the include chain: a template runs in its includer's variables
// scope, so `person_num` set by person_relationships.cfm is established in
// the person_parents.cfm it includes. Where in the includer the name is set
// is not checked. Needs the workspace resolver's include graph.
func includerWrites(fc *FileContext) map[string]bool {
	if fc.Resolver == nil || fc.Resolver.FS == nil {
		return nil
	}

	out := map[string]bool{}
	visited := map[string]bool{strings.ToLower(filepath.Clean(fc.Path)): true}
	level := []string{fc.Path}

	for depth := 0; depth < maxIncluderDepth && len(level) > 0; depth++ {
		var next []string

		for _, file := range level {
			for _, inc := range fc.Resolver.IncludersOf(file) {
				key := strings.ToLower(filepath.Clean(inc))
				if visited[key] {
					continue
				}

				visited[key] = true

				content, err := fc.Resolver.FS.ReadFile(inc)
				if err != nil {
					continue
				}

				for _, name := range templateWrites(fc.Resolver, inc, content) {
					out[name] = true
				}

				next = append(next, inc)
			}
		}

		level = next
	}

	return out
}

func cutPrefixFold(s, prefix string) (string, bool) {
	if len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
		return s[len(prefix):], true
	}

	return s, false
}

// templateWrites returns the lowercased names the includer at path sets.
// Every template an includer includes asks for them, so they are cached
// (templateNames): a common includer was analysed once for each.
func templateWrites(res *resolve.Resolver, path string, content []byte) []string {
	return templateNames(res, "includer", path, content, func() []string {
		ifc := &FileContext{Path: path, Content: normalizeLineBreaks(content), Resolver: res}
		a := analyzeCFMScope(ifc)
		extra := callerWrites(ifc)
		ifc.Close()

		names := make([]string, 0, len(a.bareWrites)+len(extra))
		for _, w := range a.bareWrites {
			names = append(names, strings.ToLower(w.name))
		}

		for _, w := range extra {
			names = append(names, strings.ToLower(w.name))
		}

		return names
	})
}

// contentFactsKey is what a resolver keeps, in a *sync.Map of
// contentFactsEntry, the facts worked out from a file's content under, by
// what they are and the file's path. An entry is reused while the file's
// content is unchanged. What it was worked out from beyond that content (an
// includer's custom tags' templates) is not checked, so an editor sees a
// change there when the server restarts.
type contentFactsKey struct{}

type contentFactsEntry struct {
	sum   uint64
	facts any
}

var contentFactsSeed = maphash.MakeSeed()

// contentFacts is compute's answer for the file at path, remembered for its
// content. What compute returns is shared, and must not slice the file's text,
// which would be kept whole with it (cloneStrings).
func contentFacts[T any](res *resolve.Resolver, kind, path string, content []byte, compute func() T) T {
	v := res.Attached(contentFactsKey{}, func() any { return &sync.Map{} })
	cache, _ := v.(*sync.Map)

	key := kind + "\x00" + strings.ToLower(filepath.Clean(path))
	sum := maphash.Bytes(contentFactsSeed, content)

	if e, ok := cache.Load(key); ok {
		if e, _ := e.(contentFactsEntry); e.sum == sum {
			if facts, ok := e.facts.(T); ok {
				return facts
			}
		}
	}

	facts := compute()
	cache.Store(key, contentFactsEntry{sum: sum, facts: facts})

	return facts
}

func templateNames(res *resolve.Resolver, kind, path string, content []byte, compute func() []string) []string {
	return contentFacts(res, kind, path, content, func() []string { return cloneStrings(compute()) })
}

// cloneStrings replaces each string of ss with a copy of its own.
func cloneStrings(ss []string) []string {
	for i, s := range ss {
		ss[i] = strings.Clone(s)
	}

	return ss
}
