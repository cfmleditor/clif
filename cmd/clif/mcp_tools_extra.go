package main

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/codemap/mcp"
	"github.com/cfmleditor/clif/internal/confine"
	"github.com/cfmleditor/clif/internal/docs"
	"github.com/cfmleditor/clif/internal/frameworkapi"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/refs"
	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/route"
	"github.com/cfmleditor/clif/internal/textdiff"
	"github.com/cfmleditor/clif/internal/vfs"
	"go.lsp.dev/uri"
)

type outlineArg struct {
	Name     string `json:"name"`
	Type     string `json:"type,omitempty"`
	Required bool   `json:"required,omitempty"`
}

type outlineFunc struct {
	Name       string       `json:"name"`
	Line       uint32       `json:"line"`
	ReturnType string       `json:"returnType,omitempty"`
	Arguments  []outlineArg `json:"arguments,omitempty"`
	Generated  bool         `json:"generated,omitempty"`
}

type outlineProp struct {
	Name string `json:"name"`
	Type string `json:"type,omitempty"`
	Line uint32 `json:"line"`
}

func mcpOutline(root, file string) (any, error) {
	absList, err := absPaths(root, []string{file})
	if err != nil {
		return nil, err
	}

	abs := absList[0]

	text, err := (vfs.OS{}).ReadFileString(abs)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", file, err)
	}

	pr := parser.Parse(uri.File(abs), text)

	props := make([]outlineProp, 0, len(pr.PropertySymbols()))
	for _, p := range pr.PropertySymbols() {
		props = append(props, outlineProp{
			Name: p.Name,
			Type: p.Type,
			Line: p.Line + 1,
		})
	}

	funcs := make([]outlineFunc, 0, len(pr.Funcs))

	for i := range pr.Funcs {
		fn := &pr.Funcs[i]

		args := make([]outlineArg, 0, len(fn.Arguments))
		for _ai := range fn.Arguments {
			a := &fn.Arguments[_ai]
			args = append(args, outlineArg{
				Name:     a.Name,
				Type:     a.Type,
				Required: a.Required,
			})
		}

		funcs = append(funcs, outlineFunc{
			Name:       fn.Name,
			Line:       fn.Line + 1,
			ReturnType: fn.ReturnType,
			Arguments:  args,
			Generated:  fn.Generated,
		})
	}

	out := map[string]any{
		"file":       abs,
		"properties": props,
		"functions":  funcs,
	}

	if pr.Extends != "" {
		out["extends"] = pr.Extends
	}

	if pr.Accessors {
		out["accessors"] = true
	}

	if pr.Persistent {
		out["persistent"] = true
	}

	return out, nil
}

type hierarchyNode struct {
	Name    string `json:"name"`
	File    string `json:"file,omitempty"`
	Extends string `json:"extends,omitempty"`
	// Implements is the interfaces it names, and an interface's parents after
	// its first.
	Implements []string `json:"implements,omitempty"`
}

func mcpTypeHierarchy(ws *mcpWorkspace, root, file string) (any, error) {
	absList, err := absPaths(root, []string{file})
	if err != nil {
		return nil, err
	}

	abs := absList[0]

	env, _, err := ws.get()
	if err != nil {
		return nil, err
	}

	text, err := (vfs.OS{}).ReadFileString(abs)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", file, err)
	}

	pr := parser.Parse(uri.File(abs), text)
	compName := strings.TrimSuffix(filepath.Base(abs), filepath.Ext(abs))

	// Walk supertype chain with cycle guard.
	supertypes := make([]hierarchyNode, 0, 4)
	visited := map[string]bool{strings.ToLower(abs): true}
	curDir := filepath.Dir(abs)
	curExtends := pr.Extends

	for curExtends != "" {
		parentPath := env.resolver.ComponentPath(curExtends, curDir)
		if parentPath == "" {
			supertypes = append(supertypes, hierarchyNode{Name: curExtends})

			break
		}

		key := strings.ToLower(parentPath)
		if visited[key] {
			break
		}

		visited[key] = true

		parentExtends, _ := env.resolver.Index.ExtendsForFile(uri.File(parentPath))
		if parentExtends == "" {
			if ptext, rerr := (vfs.OS{}).ReadFileString(parentPath); rerr == nil {
				parentExtends = parser.Parse(uri.File(parentPath), ptext).Extends
			}
		}

		node := hierarchyNode{Name: curExtends, File: parentPath, Extends: parentExtends}
		if frameworkapi.IsStub(parentPath) {
			node.File = "" // clif's bundled copy: no file to open
		}

		supertypes = append(supertypes, node)

		curDir = filepath.Dir(parentPath)
		curExtends = parentExtends
	}

	// Find direct subtypes using the index's ExtendersByName map.
	extenders := env.resolver.Index.ExtendersByName()
	candidates := extenders[strings.ToLower(compName)]
	subtypes := make([]hierarchyNode, 0, len(candidates))

	for _, c := range candidates {
		childPath := cfpath.FromURI(c.URI)
		if strings.EqualFold(childPath, abs) {
			continue
		}

		// Verify the child's extends actually resolves to this file when possible.
		resolvedParent := env.resolver.ComponentPath(c.Extends, filepath.Dir(childPath))
		if resolvedParent != "" && !strings.EqualFold(resolvedParent, abs) {
			continue
		}

		subtypes = append(subtypes, hierarchyNode{
			Name:    strings.TrimSuffix(filepath.Base(childPath), filepath.Ext(childPath)),
			File:    childPath,
			Extends: c.Extends,
		})
	}

	for _, c := range env.resolver.Index.ImplementersByName()[strings.ToLower(compName)] {
		childPath := cfpath.FromURI(c.URI)

		if slices.ContainsFunc(c.Interfaces, func(iface string) bool {
			parent := env.resolver.ComponentPath(iface, filepath.Dir(childPath))

			return parent != "" && cfpath.SamePath(parent, abs)
		}) {
			subtypes = append(subtypes, hierarchyNode{
				Name:       strings.TrimSuffix(filepath.Base(childPath), filepath.Ext(childPath)),
				File:       childPath,
				Implements: c.Interfaces,
			})
		}
	}

	slices.SortFunc(subtypes, func(a, b hierarchyNode) int {
		return strings.Compare(a.File, b.File)
	})

	out := map[string]any{
		"file":       abs,
		"name":       compName,
		"extends":    pr.Extends,
		"supertypes": supertypes,
		"subtypes":   subtypes,
	}

	if len(pr.Implements) > 0 {
		out["implements"] = pr.Implements
	}

	return out, nil
}

type docSearchHit struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Description string `json:"description,omitempty"`
	Syntax      string `json:"syntax,omitempty"`
}

func mcpLookupDocs(name, query, kind string, limit int) (any, error) {
	name = strings.TrimSpace(name)
	query = strings.TrimSpace(query)
	kind = strings.ToLower(strings.TrimSpace(kind))

	if name != "" {
		if entry, ok := lookupExactDoc(name); ok {
			return map[string]any{"found": true, "entry": entry}, nil
		}

		return map[string]any{"found": false, "name": name}, nil
	}

	if kind != "" && kind != "function" && kind != "tag" && kind != "member" {
		return nil, fmt.Errorf("unknown kind %q: use function, tag or member", kind)
	}

	q := strings.ToLower(query)

	var hits []docSearchHit

	if kind == "" || kind == "function" {
		for _, e := range docs.AllFunctions() {
			if docMatches(e.Name, e.Description, q) {
				hits = append(hits, docSearchHit{Name: e.Name, Kind: "function", Description: e.Description, Syntax: e.Syntax})
			}
		}
	}

	if kind == "" || kind == "tag" {
		for _, e := range docs.AllTags() {
			if docMatches(e.Name, e.Description, q) {
				hits = append(hits, docSearchHit{Name: e.Name, Kind: "tag", Description: e.Description, Syntax: e.Syntax})
			}
		}
	}

	if kind == "" || kind == "member" {
		for _, m := range docs.AllMemberFunctions() {
			desc := ""
			syntax := ""

			if m.Entry != nil {
				desc = m.Entry.Description
				syntax = m.Entry.Member
			}

			if docMatches(m.Name, desc, q) {
				hits = append(hits, docSearchHit{Name: m.Name, Kind: "member", Description: desc, Syntax: syntax})
			}
		}
	}

	slices.SortFunc(hits, func(a, b docSearchHit) int {
		aExact := strings.EqualFold(a.Name, query)
		bExact := strings.EqualFold(b.Name, query)

		if aExact != bExact {
			if aExact {
				return -1
			}

			return 1
		}

		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})

	return mcp.Limited("results", hits, limit), nil
}

func lookupExactDoc(name string) (*docs.Entry, bool) {
	if e, ok := docs.LookupFunction(name); ok {
		return e, true
	}

	if e, ok := docs.LookupTag(name); ok {
		return e, true
	}

	// Support "type.member" (e.g. "array.map" or "struct.each").
	if typ, mem, ok := strings.Cut(name, "."); ok && typ != "" && mem != "" {
		for _, mf := range docs.MemberFunctionsForType(strings.ToLower(typ)) {
			if strings.EqualFold(mf.Name, mem) && mf.Entry != nil {
				return mf.Entry, true
			}
		}
	}

	return nil, false
}

func docMatches(name, desc, q string) bool {
	return strings.Contains(strings.ToLower(name), q) || strings.Contains(strings.ToLower(desc), q)
}

type structureProblem struct {
	File     string `json:"file"`
	Line     int    `json:"line"`
	Column   int    `json:"column"`
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Message  string `json:"message"`
}

func mcpCheckStructure(root string, paths []string, limit int) (any, error) {
	abs, err := absPaths(root, paths)
	if err != nil {
		return nil, err
	}

	files := cfpath.CollectCFML(vfs.OS{}, abs)
	if len(files) == 0 {
		return nil, errors.New("no CFML files under the paths given")
	}

	var problems []structureProblem

	for _, f := range files {
		content, rerr := (vfs.OS{}).ReadFileString(f)
		if rerr != nil {
			continue
		}

		lines := parser.NewLineTable(content)

		for _, p := range parser.TagProblems(content) {
			line := lines.LineOf(p.Start)
			col := lex.UTF16Len(content[lines[line]:p.Start]) + 1
			sev := "error"

			if p.Warning {
				sev = "warning"
			}

			problems = append(problems, structureProblem{
				File:     f,
				Line:     line + 1,
				Column:   col,
				Severity: sev,
				Code:     string(p.Kind),
				Message:  p.Message,
			})
		}

		spans := parser.FunctionSpansOf(f, content)
		for _, d := range parser.DuplicateArguments(content, spans) {
			line := lines.LineOf(d.Start)
			col := lex.UTF16Len(content[lines[line]:d.Start]) + 1
			problems = append(problems, structureProblem{
				File:     f,
				Line:     line + 1,
				Column:   col,
				Severity: "error",
				Code:     "duplicate-argument",
				Message:  "Duplicate argument '" + d.Name + "' in function '" + d.Function + "'",
			})
		}
	}

	out := mcp.Limited("problems", problems, limit)
	out["filesChecked"] = len(files)

	return out, nil
}

type routeTargetResult struct {
	Kind      string `json:"kind"`
	Component string `json:"component,omitempty"`
	Method    string `json:"method,omitempty"`
	File      string `json:"file,omitempty"`
	Alias     string `json:"alias,omitempty"`
}

func mcpResolveRoute(ws *mcpWorkspace, root, routeStr, file string) (any, error) {
	env, cfg, err := ws.get()
	if err != nil {
		return nil, err
	}

	if cfg == nil {
		return map[string]any{
			"route":      routeStr,
			"configured": false,
			"targets":    []routeTargetResult{},
			"note":       "No routes block is configured in .clif.json for " + root + ".",
		}, nil
	}

	rr := routeResolver(vfs.OS{}, env.resolver, cfg)
	if rr == nil || !rr.Config.Enabled() {
		return map[string]any{
			"route":      routeStr,
			"configured": false,
			"targets":    []routeTargetResult{},
			"note":       "No routes block is configured in .clif.json for " + root + ".",
		}, nil
	}

	if file != "" {
		abs, err := absPaths(root, []string{file})
		if err != nil {
			return nil, err
		}

		file = abs[0]
	}

	rawTargets := rr.ResolveFrom(file, &route.Ref{Value: strings.TrimSpace(routeStr)})
	targets := make([]routeTargetResult, 0, len(rawTargets))

	for i := range rawTargets {
		t := &rawTargets[i]
		targets = append(targets, routeTargetResult{
			Kind:      string(t.Kind),
			Component: t.Component,
			Method:    t.Method,
			File:      t.Path,
			Alias:     t.Alias,
		})
	}

	return map[string]any{
		"route":      routeStr,
		"configured": true,
		"targets":    targets,
		"count":      len(targets),
	}, nil
}

type formatCheckEntry struct {
	File      string `json:"file"`
	Formatted bool   `json:"formatted"`
	Error     string `json:"error,omitempty"`
	Diff      string `json:"diff,omitempty"`
}

func mcpCheckFormat(root string, paths []string, includeDiff bool, limit int) (any, error) {
	abs, err := absPaths(root, paths)
	if err != nil {
		return nil, err
	}

	files := cfpath.CollectCFML(vfs.OS{}, abs)
	if len(files) == 0 {
		return nil, errors.New("no CFML files under the paths given")
	}

	if len(files) == 1 {
		includeDiff = true
	}

	optsFor := formatOptionsFor(root, false)

	var (
		changed []formatCheckEntry
		errored int
	)

	for _, f := range files {
		var orig, formatted []byte

		opts, ferr := optsFor(f)
		if ferr == nil {
			orig, formatted, ferr = formatFile(f, &opts)
		}

		if ferr != nil {
			errored++

			changed = append(changed, formatCheckEntry{
				File:      f,
				Formatted: false,
				Error:     ferr.Error(),
			})

			continue
		}

		if bytes.Equal(orig, formatted) {
			continue
		}

		entry := formatCheckEntry{
			File:      f,
			Formatted: false,
		}

		if includeDiff {
			entry.Diff = lineDiff(string(orig), string(formatted), 60)
		}

		changed = append(changed, entry)
	}

	out := mcp.Limited("files", changed, limit)
	out["filesChecked"] = len(files)
	out["needsFormatting"] = len(changed) - errored
	out["errors"] = errored

	return out, nil
}

// diffWindow is how many lines from the first difference on lineDiff compares.
// Only the first few differences are shown, and the comparison's cost grows
// with the square of what differs.
const diffWindow = 400

// lineDiff is the first maxLines lines that differ between before and after, a
// removed line as "L<its line before> - text", an added one as "L<its line
// after> + text".
func lineDiff(before, after string, maxLines int) string {
	same, a, aHas, b, bHas := trimDiffLines(before, after)
	if !aHas && !bHas {
		return ""
	}

	aLines, aCut := takeWindowLines(a, aHas, diffWindow)
	bLines, bCut := takeWindowLines(b, bHas, diffWindow)
	cut := aCut || bCut
	aSlice, bSlice := aLines, bLines

	var sb strings.Builder

	emitted := 0
	emit := func(line int, sign, text string) bool {
		if emitted == maxLines {
			cut = true

			return false
		}

		emitted++

		fmt.Fprintf(&sb, "L%d %s %s\n", same+line+1, sign, text)

		return true
	}

show:
	for i, h := range textdiff.Hunks(aSlice, bSlice) {
		// Where the window cuts the two at different places, their ends differ
		// for that alone.
		if cut && i > 0 && (h.AEnd == len(aSlice) || h.BEnd == len(bSlice)) {
			break
		}

		for n := h.AStart; n < h.AEnd; n++ {
			if !emit(n, "-", aSlice[n]) {
				break show
			}
		}

		for n := h.BStart; n < h.BEnd; n++ {
			if !emit(n, "+", bSlice[n]) {
				break show
			}
		}
	}

	if cut {
		sb.WriteString("... (diff truncated)\n")
	}

	return sb.String()
}

// trimDiffLines strips identical leading and trailing lines from before and
// after without allocating line slices for the whole file.
func trimDiffLines(before, after string) (same int, a string, aHas bool, b string, bHas bool) {
	a, aHas = before, true
	b, bHas = after, true

	for aHas && bHas {
		al, aRest, aNext := strings.Cut(a, "\n")
		bl, bRest, bNext := strings.Cut(b, "\n")

		if al != bl {
			break
		}

		same++
		a, aHas = aRest, aNext
		b, bHas = bRest, bNext
	}

	for aHas && bHas {
		var (
			al, aPrev string
			aNext     bool
		)

		if idx := strings.LastIndexByte(a, '\n'); idx >= 0 {
			al, aPrev, aNext = a[idx+1:], a[:idx], true
		} else {
			al = a
		}

		var (
			bl, bPrev string
			bNext     bool
		)

		if idx := strings.LastIndexByte(b, '\n'); idx >= 0 {
			bl, bPrev, bNext = b[idx+1:], b[:idx], true
		} else {
			bl = b
		}

		if al != bl {
			break
		}

		a, aHas = aPrev, aNext
		b, bHas = bPrev, bNext
	}

	return same, a, aHas, b, bHas
}

func takeWindowLines(s string, has bool, limit int) (lines []string, truncated bool) {
	for has {
		if len(lines) == limit {
			return lines, true
		}

		var line string

		line, s, has = strings.Cut(s, "\n")
		lines = append(lines, line)
	}

	return lines, false
}

// mcpReadSnippet reads a bounded, 1-based line-numbered source snippet from
// file (resolved against root when relative and strictly confined within root).
// When line > 0 lies inside a function span, the enclosing function body is
// returned (up to maxLines).
func mcpReadSnippet(root, file string, line, maxLines int) (string, error) {
	if maxLines <= 0 {
		maxLines = 80
	}

	target := file
	if !filepath.IsAbs(target) {
		target = filepath.Join(root, filepath.FromSlash(target))
	}

	abs, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}

	if err := withinRoot(file, abs, confine.Roots(root)); err != nil {
		return "", err
	}

	content, err := (vfs.OS{}).ReadFileString(abs)
	if err != nil {
		return "", err
	}

	lt := parser.NewLineTable(content)
	totalLines := len(lt)

	startLine := 1
	endLine := min(totalLines, maxLines)

	if line > 0 {
		startLine = min(line, totalLines)
		endLine = min(totalLines, startLine+maxLines-1)

		// Prefer the exact enclosing function body when available.
		spans := parser.FunctionSpansOf(abs, content)
		for i := range spans {
			sp := &spans[i]
			sLine := lt.LineOf(sp.Start) + 1
			eLine := lt.LineOf(max(sp.End-1, sp.Start)) + 1

			if line >= sLine && line <= eLine {
				startLine = sLine
				endLine = min(eLine, startLine+maxLines-1)

				break
			}
		}
	}

	var sb strings.Builder

	for ln := startLine; ln <= endLine; ln++ {
		text, _ := lt.Line(content, ln-1)
		fmt.Fprintf(&sb, "%4d: %s\n", ln, text)
	}

	if endLine < totalLines && line <= 0 {
		fmt.Fprintf(&sb, "... (%d more lines)\n", totalLines-endLine)
	}

	return sb.String(), nil
}

// mcpLiveExplore answers explore queries without a pre-built code map by
// combining file outlines, live definitions, line-numbered source snippets,
// and workspace references in a single call.
func mcpLiveExplore(ws *mcpWorkspace, root, query string, includeSource bool) (any, error) {
	candidate := query
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(root, filepath.FromSlash(candidate))
	}

	// Before anything asks whether it exists: an answer that differed for a
	// path outside the workspace would say what is on the host.
	if err := withinRoot(query, candidate, confine.Roots(root)); err != nil {
		return nil, err
	}

	if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
		return mcpExploreFile(ws, root, query, candidate, includeSource)
	}

	env, _, err := ws.get()
	if err != nil {
		return nil, err
	}

	defs := definitionsOnDisk(env.resolver, query)
	components := componentsNamed(env.resolver, root, query)

	// A component's name, and no function's: its file is the answer.
	if len(defs) == 0 && len(components) == 1 && withinRoot(query, components[0], confine.Roots(root)) == nil {
		out, err := mcpExploreFile(ws, root, query, components[0], includeSource)
		if err != nil {
			return nil, err
		}

		entries, scanned := refs.FindCounted(vfs.OS{}, []string{root}, &refs.Options{Component: query, ComponentFile: components[0], Resolver: env.resolver})
		out["references"] = referencesResult(entries, scanned, query, 30)

		return out, nil
	}

	defResults := make([]map[string]any, 0, min(len(defs), 5))

	for i, d := range defs {
		if i >= 5 {
			break
		}

		defPath := cfpath.FromURI(string(d.URI))
		entry := map[string]any{
			"name":       d.Name,
			"file":       defPath,
			"line":       d.Line + 1,
			"returnType": d.ReturnType,
		}

		if includeSource {
			if src, serr := mcpReadSnippet(root, defPath, int(d.Line)+1, 60); serr == nil {
				entry["source"] = src
			}
		}

		defResults = append(defResults, entry)
	}

	refsRes, _ := mcpFindRefsWithResolver(env.resolver, root, query, []string{root}, 30)

	out := map[string]any{
		"query":       query,
		"mode":        "live-symbol",
		"definitions": defResults,
		"references":  refsRes,
	}

	if len(defs) > len(defResults) {
		out["definitionsTotal"] = len(defs)
	}

	if len(components) > 0 {
		out["components"] = components[:min(len(components), 10)]
	}

	if len(components) > 10 {
		out["componentsTotal"] = len(components)
	}

	return out, nil
}

// definitionsOnDisk is every function of a name, in file order: the index
// holds them in the order a parallel scan finished, and a framework's bundled
// API is in no file an assistant could open.
func definitionsOnDisk(r *resolve.Resolver, name string) []*parser.FunctionDef {
	defs := slices.DeleteFunc(r.Index.Lookup(name), func(d *parser.FunctionDef) bool {
		return frameworkapi.IsStubURI(string(d.URI))
	})

	slices.SortFunc(defs, func(a, b *parser.FunctionDef) int {
		return cmp.Or(strings.Compare(string(a.URI), string(b.URI)), cmp.Compare(a.Line, b.Line))
	})

	return defs
}

// componentsNamed is the workspace's components a query names: the one a
// dotted path resolves to from root, else every one with that file name, in
// path order.
func componentsNamed(r *resolve.Resolver, root, query string) []string {
	query = strings.TrimSpace(query)

	if strings.Contains(query, ".") {
		if file := r.ComponentPath(query, root); file != "" && !frameworkapi.IsStub(file) {
			return []string{file}
		}

		return nil
	}

	return refs.ComponentsNamed(r, query)
}

// mcpExploreFile is mcpLiveExplore's answer for one file.
func mcpExploreFile(ws *mcpWorkspace, root, query, file string, includeSource bool) (map[string]any, error) {
	outline, err := mcpOutline(root, file)
	if err != nil {
		return nil, err
	}

	out := map[string]any{
		"query":   query,
		"mode":    "live-file",
		"outline": outline,
	}

	if strings.EqualFold(filepath.Ext(file), ".cfc") {
		if hier, herr := mcpTypeHierarchy(ws, root, file); herr == nil {
			out["hierarchy"] = hier
		}
	}

	if includeSource {
		if src, serr := mcpReadSnippet(root, file, 0, 100); serr == nil {
			out["source"] = src
		}
	}

	return out, nil
}
