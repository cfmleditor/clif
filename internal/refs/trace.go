package refs

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/graph"
	"github.com/cfmleditor/clif/internal/lex"
	cflog "github.com/cfmleditor/clif/internal/log"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/vfs"
)

const (
	maxTraceHops   = 10
	maxTracedFuncs = 500
)

type traceFuncRef struct {
	name  string
	file  string
	depth int

	// uncertain is set when what the function calls was not resolved, so that
	// it may not reach the traced function at all: nor may its callers.
	uncertain bool
}

// TraceResult holds the output of a recursive reference trace.
type TraceResult struct {
	Entries []Entry
	Summary string
	Graph   graph.Graph
}

// Trace finds all callers of funcName, then recursively traces callers of
// wrapper functions up to maxDepth levels. Entries found via recursion are
// stamped with Depth (hop count from the original target) and Via/ViaFile
// (the wrapper function that hop's calls reach through) so callers can tell
// a direct call to the target apart from a call to some other same-named
// function that itself, further down the chain, reaches the target.
func Trace(fsys vfs.FS, roots []string, opts *Options) []Entry {
	files := cfpath.CollectCFML(fsys, roots)
	entries := findInFiles(fsys, files, opts)

	// Recursively trace callers that are inside a named function.
	// Each recursive level verifies calls resolve to the file containing the wrapper.
	// A copy, not the caller's: each recursion below rewrites FuncName and
	// SourceFile on it.
	recurseOpts := *opts
	// The related files belong to the function traced first, not to the
	// wrappers the recursion moves on to.
	recurseOpts.AlsoSources = nil

	tracedFuncs := make(map[string]bool)
	tracedFuncs[opts.SourceFile+"\t"+strings.ToLower(opts.FuncName)] = true

	for range maxTraceHops {
		if stopped(opts.Done) {
			break
		}

		var newFuncs []traceFuncRef

		at := map[string]int{} // where in newFuncs each function stands

		for i := range entries {
			if len(tracedFuncs) >= maxTracedFuncs {
				break
			}

			e := &entries[i]

			key := e.File + "\t" + strings.ToLower(e.Function)
			if e.Function != "" && !tracedFuncs[key] {
				tracedFuncs[key] = true

				at[key] = len(newFuncs)

				newFuncs = append(newFuncs, traceFuncRef{name: e.Function, file: e.File, depth: e.Depth + 1, uncertain: !e.Resolved})
			} else if j, found := at[key]; found && e.Resolved {
				newFuncs[j].uncertain = false
			}
		}

		if len(newFuncs) == 0 {
			break
		}

		if recurseOpts.Component == "" {
			entries = append(entries, findTraceHopInFiles(fsys, files, newFuncs, &recurseOpts)...)

			continue
		}

		for _, fr := range newFuncs {
			recurseOpts.FuncName = fr.name
			recurseOpts.SourceFile = fr.file
			extra := findInFiles(fsys, files, &recurseOpts)

			for i := range extra {
				extra[i].Depth = fr.depth
				extra[i].Via = fr.name
				extra[i].ViaFile = fr.file
				extra[i].doubt(fr)
			}

			entries = append(entries, extra...)
		}
	}

	return dedupEntries(entries)
}

// findTraceHopInFiles scans files once for all wrapper functions in targets,
// avoiding O(len(targets) * len(files)) redundant disk reads and parses.
func findTraceHopInFiles(fsys vfs.FS, files []string, targets []traceFuncRef, baseOpts *Options) []Entry {
	byName := make(map[string][]traceFuncRef, len(targets))
	uniqueNames := make([]string, 0, len(targets))

	for _, fr := range targets {
		low := strings.ToLower(fr.name)
		if low == "" {
			continue
		}

		if _, exists := byName[low]; !exists {
			uniqueNames = append(uniqueNames, low)
		}

		byName[low] = append(byName[low], fr)
	}

	if len(uniqueNames) == 0 {
		return nil
	}

	var (
		mu      sync.Mutex
		wg      sync.WaitGroup
		results []Entry
		sem     = make(chan struct{}, 8)
	)

	for _, f := range files {
		if stopped(baseOpts.Done) {
			break
		}

		wg.Add(1)

		sem <- struct{}{}

		go func() {
			defer wg.Done()
			defer func() { <-sem }()

			found := findTraceHopInFileRecovered(fsys, f, uniqueNames, byName, baseOpts)
			if len(found) == 0 {
				return
			}

			mu.Lock()

			results = append(results, found...)

			mu.Unlock()
		}()
	}

	wg.Wait()

	return results
}

func findTraceHopInFileRecovered(fsys vfs.FS, f string, uniqueNames []string, byName map[string][]traceFuncRef, baseOpts *Options) (entries []Entry) {
	defer func() {
		if rec := recover(); rec != nil {
			cflog.Recovered(nil, "reference trace panic", rec, cflog.String("file", f))

			entries = nil
		}
	}()

	return findTraceHopInFile(fsys, f, uniqueNames, byName, baseOpts)
}

func findTraceHopInFile(fsys vfs.FS, f string, uniqueNames []string, byName map[string][]traceFuncRef, baseOpts *Options) []Entry {
	content, err := vfs.ReadString(fsys, f)
	if err != nil {
		return nil
	}

	content, isText := cfpath.AsTextString(content)
	if !isText {
		return nil
	}

	var matched []string

	for _, name := range uniqueNames {
		if lex.IndexFold(content, name) >= 0 {
			matched = append(matched, name)
		}
	}

	if len(matched) == 0 {
		return nil
	}

	m := newMatcher(baseOpts.Resolver, f, content, matched)
	pr := m.pr

	var out []Entry

	for j := range pr.Calls {
		call := &pr.Calls[j]
		for _, fr := range byName[strings.ToLower(call.FuncName)] {
			hopOpts := *baseOpts
			hopOpts.FuncName = fr.name
			hopOpts.SourceFile = fr.file

			resolved, ok := m.match(call, &hopOpts)
			if !ok {
				continue
			}

			e := callEntry(call, pr, f, resolved, &hopOpts)
			e.Depth = fr.depth
			e.Via = fr.name
			e.ViaFile = fr.file
			e.doubt(fr)
			out = append(out, e)
		}
	}

	return out
}

// doubt marks an entry found by way of a call that was not resolved: it is a
// call of fr, but fr may not reach the function traced.
func (e *Entry) doubt(fr traceFuncRef) {
	if fr.uncertain && e.Resolved {
		e.Resolved = false
		e.Reason = "a call of '" + fr.name + "', which was not resolved to the traced function"
	}
}

// dedupEntries drops exact repeats of the same call site. These arise because
// an unqualified/unresolved call (no known component) can't be verified
// against any particular target, so it passes as a candidate match at every
// depth Trace searches for — the same line then surfaces once per depth.
// Keeps the first occurrence, which is the shallowest (Trace searches depth
// 0 before recursing), so the more direct relationship wins.
func dedupEntries(entries []Entry) []Entry {
	seen := make(map[string]bool, len(entries))
	out := make([]Entry, 0, len(entries))

	for i := range entries {
		e := &entries[i]

		// Two calls on one line carry the same text; where each stands tells
		// them apart, and a repeat of one call stands in the same place.
		key := fmt.Sprintf("%s\t%d\t%s\t%s\t%d", e.File, e.Line, e.Function, e.Call, startKey(e))
		if seen[key] {
			continue
		}

		seen[key] = true

		out = append(out, *e)
	}

	return out
}

// FormatResult builds a summary and graph from trace entries.
func FormatResult(entries []Entry, funcName, sourceURI string, roots []string) TraceResult {
	sourceRel := relativePath(fileuri.From(sourceURI), roots)

	return TraceResult{
		Entries: entries,
		Summary: traceSummary(entries, funcName, sourceRel, roots),
		Graph:   graph.Graph{Direction: "TD", Edges: traceEdges(entries, funcName, sourceRel, roots)},
	}
}

// traceSummary is FormatResult's text: the entries grouped by how far they
// are from the traced function.
func traceSummary(entries []Entry, funcName, sourceRel string, roots []string) string {
	lines := make([]string, 0, 1+len(entries))
	lines = append(lines, fmt.Sprintf("Calls to '%s' (%s): %d match(es)", funcName, sourceRel, len(entries)))

	// Group by relationship to the traced target: depth 0 is a direct call;
	// depth N>0 is a call to some other same-named "wrapper" function that,
	// N hops further on, itself reaches the target — grouping by (depth, via)
	// makes that chain explicit instead of flattening every hit into one list.
	type groupKey struct {
		depth   int
		via     string
		viaFile string
	}

	var order []groupKey

	groups := make(map[groupKey][]Entry)

	for i := range entries {
		e := &entries[i]

		gk := groupKey{depth: e.Depth, via: e.Via, viaFile: e.ViaFile}
		if _, ok := groups[gk]; !ok {
			order = append(order, gk)
		}

		groups[gk] = append(groups[gk], *e)
	}

	sort.SliceStable(order, func(i, j int) bool { return order[i].depth < order[j].depth })

	for _, gk := range order {
		if gk.depth == 0 {
			lines = append(lines, "", "Direct calls:")
		} else {
			viaRel := relativePath(gk.viaFile, roots)
			lines = append(lines, "", fmt.Sprintf(
				"Indirect (%d hop%s) — via %s::%s, which itself calls the target:",
				gk.depth, pluralS(gk.depth), viaRel, gk.via,
			))
		}

		for i := range groups[gk] {
			lines = append(lines, entrySummaryLine(&groups[gk][i], roots))
		}
	}

	return strings.Join(lines, "\n")
}

// entrySummaryLine is one entry's line in the summary.
func entrySummaryLine(e *Entry, roots []string) string {
	rel := relativePath(e.File, roots)

	marker := ""
	if !e.Resolved {
		marker = " [unresolved]"
		if e.Reason != "" {
			marker = " [unresolved: " + e.Reason + "]"
		}
	}

	caller := ""
	if e.Function != "" {
		caller = " in " + e.Function + "()"
	}

	call := ""
	if e.Call != "" {
		call = "  " + e.Call
	}

	return fmt.Sprintf("  %s:%d%s%s%s", rel, e.Line+1, marker, caller, call)
}

// traceNode is a call site as a graph node.
type traceNode struct {
	label, fileBase string
	entry           *Entry
}

// traceEdges is FormatResult's graph: an edge into each call site, from the
// traced function or from the entry whose file the call's component names.
func traceEdges(entries []Entry, funcName, sourceRel string, roots []string) []graph.Edge {
	sourceLabel := sourceRel + "::" + funcName
	sourceBase := strings.ToLower(strings.TrimSuffix(filepath.Base(sourceRel), filepath.Ext(sourceRel)))

	nodes := make([]traceNode, 0, len(entries))
	byFileBase := make(map[string][]int, len(entries))
	seen := make(map[string]bool, len(entries))

	for i := range entries {
		e := &entries[i]

		rel := relativePath(e.File, roots)

		label := fmt.Sprintf("%s:%d", rel, e.Line+1)
		if e.Function != "" {
			label += "::" + e.Function
		}

		if seen[label] {
			continue
		}

		seen[label] = true
		fileBase := strings.ToLower(strings.TrimSuffix(filepath.Base(e.File), filepath.Ext(e.File)))
		idx := len(nodes)
		nodes = append(nodes, traceNode{label: label, fileBase: fileBase, entry: e})

		// Keep at most two node indices per fileBase so edgeSource can find
		// the first other node (j != i) in O(1).
		if len(byFileBase[fileBase]) < 2 {
			byFileBase[fileBase] = append(byFileBase[fileBase], idx)
		}
	}

	edges := make([]graph.Edge, 0, len(nodes))

	for i := range nodes {
		from, dashed := edgeSource(nodes[i].entry, i, nodes, byFileBase, sourceLabel, sourceBase)
		edges = append(edges, graph.Edge{From: from, To: nodes[i].label, Dashed: dashed})
	}

	return edges
}

// edgeSource is where the edge into node i starts: the node for the file its
// component names, when that is another entry's file, else the traced
// function, dashed when the call did not resolve.
func edgeSource(e *Entry, i int, nodes []traceNode, byFileBase map[string][]int, sourceLabel, sourceBase string) (string, bool) {
	if e.Component == "" {
		return sourceLabel, !e.Resolved
	}

	compBase := strings.ToLower(e.Component)
	if dotIdx := strings.LastIndexByte(compBase, '.'); dotIdx >= 0 {
		compBase = compBase[dotIdx+1:]
	}

	compBase = strings.TrimSuffix(compBase, ".cfc")
	if compBase == sourceBase {
		return sourceLabel, !e.Resolved
	}

	for _, j := range byFileBase[compBase] {
		if j != i {
			return nodes[j].label, false
		}
	}

	return sourceLabel, !e.Resolved
}

func pluralS(n int) string {
	if n == 1 {
		return ""
	}

	return "s"
}

func relativePath(path string, roots []string) string {
	rel := path
	for _, root := range roots {
		if r, err := filepath.Rel(root, path); err == nil && len(r) < len(rel) {
			rel = r
		}
	}

	return rel
}

// startKey is where the entry's call stands in its file, or -1 when that is not
// known, for the entries that differ only by where on a line they are.
func startKey(e *Entry) int {
	if !e.HasStart {
		return -1
	}

	return e.Start
}
