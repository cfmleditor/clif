package codemap

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/cfmleditor/clif/internal/graph"
)

// WriteJSON writes the map as indented JSON. This is the canonical artifact: every
// other format here is a view of it, and a consumer that wants a question none of
// them answers should read this rather than parse a picture.
func (m *Map) WriteJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")

	return enc.Encode(m)
}

// WriteJSONL writes one node or edge per line. At a few hundred thousand edges the
// indented form is a file no editor will open and no stream processor should have
// to buffer; this one pipes into jq line by line.
func (m *Map) WriteJSONL(w io.Writer) error {
	enc := json.NewEncoder(w)

	for i := range m.Nodes {
		err := enc.Encode(struct {
			Type string `json:"type"`
			Node
		}{"node", m.Nodes[i]})
		if err != nil {
			return err
		}
	}

	for i := range m.Edges {
		err := enc.Encode(struct {
			Type string `json:"type"`
			Edge
		}{"edge", m.Edges[i]})
		if err != nil {
			return err
		}
	}

	return nil
}

// Graph converts the map to the shared renderer's shape, for Mermaid and plain DOT.
// Dynamic edges come out dashed, which is the one distinction that format can carry.
func (m *Map) Graph() *graph.Graph {
	idx := m.NodeIndex()
	g := &graph.Graph{Direction: "LR"}

	for i := range m.Edges {
		e := &m.Edges[i]
		if !structural(e.Kind) {
			continue
		}

		g.Edges = append(g.Edges, graph.Edge{
			From:     label(idx, e.From),
			To:       label(idx, e.To),
			Dashed:   e.Dynamic,
			FromFile: fileOf(idx, e.From),
			ToFile:   fileOf(idx, e.To),
		})
	}

	return g
}

func fileOf(idx map[string]*Node, id string) string {
	if n, ok := idx[id]; ok {
		return n.File
	}

	return ""
}

func label(idx map[string]*Node, id string) string {
	n, ok := idx[id]
	if !ok {
		return id
	}

	if n.Kind == KindFunction {
		return path.Base(n.File) + "." + n.Name
	}

	if n.Kind == KindPackage {
		return n.Name
	}

	return n.Name
}

// WriteDOT writes Graphviz DOT with a cluster per directory, node colour by kind
// and edge style by relationship.
//
// This is the richer sibling of Map.Graph().DOT(): clusters are what make a
// mid-sized graph readable, and Graphviz is the only one of these formats that
// does the layout well enough for them to be worth expressing.
func (m *Map) WriteDOT(w io.Writer) error {
	bw := bufio.NewWriterSize(w, 64*1024)

	var writeErr error

	writeStr := func(s string) {
		if writeErr == nil {
			_, writeErr = bw.WriteString(s)
		}
	}
	writef := func(format string, args ...any) {
		if writeErr == nil {
			_, writeErr = fmt.Fprintf(bw, format, args...)
		}
	}

	writeStr("digraph codemap {\n")
	writeStr("  rankdir=LR;\n  compound=true;\n")
	writeStr("  node [shape=box style=\"rounded,filled\" fontname=\"Helvetica\" fontsize=10];\n")
	writeStr("  edge [fontname=\"Helvetica\" fontsize=8];\n")

	groups := make(map[string][]*Node)
	order := []string{}

	for i := range m.Nodes {
		n := &m.Nodes[i]
		dir := dirOf(n)

		if _, ok := groups[dir]; !ok {
			order = append(order, dir)
		}

		groups[dir] = append(groups[dir], n)
	}

	sort.Strings(order)

	for i, dir := range order {
		writef("  subgraph cluster_%d {\n    label=%q;\n    style=dotted;\n", i, dir)

		for _, n := range groups[dir] {
			writef("    %q [label=%q fillcolor=%q];\n", n.ID, dotLabel(n), fillFor(n))
		}

		writeStr("  }\n")
	}

	for i := range m.Edges {
		e := &m.Edges[i]
		if !structural(e.Kind) {
			continue
		}

		writef("  %q -> %q [color=%q", e.From, e.To, colorFor(e.Kind))

		if e.Dynamic {
			writeStr(" style=dashed")
		}

		if e.Count > 1 {
			writef(" label=%q", strconv.Itoa(e.Count))
		}

		writeStr("];\n")
	}

	writeStr("}\n")

	if writeErr != nil {
		return writeErr
	}

	return bw.Flush()
}

func dotLabel(n *Node) string {
	if n.Kind == KindFunction {
		return n.Name + "()"
	}

	return n.Name
}

func fillFor(n *Node) string {
	if n.Entry {
		return "#ffe0b2"
	}

	switch n.Kind {
	case KindFunction:
		return "#e3f2fd"
	case KindFile:
		return "#f1f8e9"
	case KindPackage:
		return "#ede7f6"
	case KindExternal:
		return "#fbe9e7"
	default:
		return "#ffffff"
	}
}

func colorFor(kind EdgeKind) string {
	switch kind {
	case EdgeCalls:
		return "#546e7a"
	case EdgeInstantiates:
		return "#8e24aa"
	case EdgeExtends:
		return "#2e7d32"
	case EdgeIncludes:
		return "#ef6c00"
	case EdgeRoute:
		return "#00838f"
	case EdgeContains:
		return "#bdbdbd"
	default:
		return "#000000"
	}
}

// WriteMermaid writes a Mermaid diagram, for pasting into a README or a ticket.
//
// It is capped, and that is not a limitation to work around: Mermaid renders in a
// browser and falls over in the low thousands of nodes. A map big enough to need a
// cap should be collapsed to package level first, where it fits and says something.
func (m *Map) WriteMermaid(w io.Writer, maxEdges int) error {
	g := m.Graph()
	note := ""

	if n := len(g.Edges); maxEdges > 0 && n > maxEdges {
		g.Edges = g.Edges[:maxEdges]
		note = fmt.Sprintf("%%%% the first %d of %d connections\n", maxEdges, n)
	}

	_, err := io.WriteString(w, g.Mermaid()+"\n"+note)

	return err
}

// WriteText writes the summary a terminal wants: the counts, then the findings that
// are worth acting on. A 40,000-node picture is not a report; these five lists are.
func (m *Map) WriteText(w io.Writer, limit int) error {
	var b strings.Builder

	m.writeCounts(&b)
	m.writeIslands(&b, limit)
	m.writeHubs(&b, limit)
	m.writeCycles(&b, limit)
	m.writeOrphans(&b, limit)

	_, err := io.WriteString(w, b.String())

	return err
}

// capped is the first limit items, or all of them when limit is not positive.
func capped[T any](items []T, limit int) []T {
	if limit > 0 && len(items) > limit {
		return items[:limit]
	}

	return items
}

// writeCounts is the header of the report: sizes, call-site confidence, and
// what the build could not read.
func (m *Map) writeCounts(b *strings.Builder) {
	fmt.Fprintf(b, "Code map of %s (%s level)\n\n", m.Root, m.Level)
	fmt.Fprintf(b, "  %d nodes, %d edges\n", len(m.Nodes), len(m.Edges))
	fmt.Fprintf(b, "  %d files, %d functions\n", m.Stats.Files, m.Stats.Functions)
	fmt.Fprintf(b, "  %d call sites: %d resolved, %d dynamic, %d unresolved, %d builtin\n",
		m.Stats.CallSites, m.Stats.Resolved, m.Stats.Dynamic, m.Stats.Unresolved, m.Stats.Builtin)

	if m.Stats.CallSites > 0 {
		pct := float64(m.Stats.Resolved) * 100 / float64(m.Stats.CallSites)
		fmt.Fprintf(b, "  %.1f%% of call sites resolved to a definition\n", pct)
	}

	if m.Stats.Failed > 0 {
		fmt.Fprintf(b, "  %d files could not be scanned (an internal error, recorded on stderr or in the crash log)\n", m.Stats.Failed)
	}

	if m.Stats.Unreadable > 0 {
		fmt.Fprintf(b, "  %d files unreadable or binary\n", m.Stats.Unreadable)
	}

	if m.Stats.Routes > 0 {
		resolved := m.Stats.Routes - m.Stats.RoutesUnresolved
		fmt.Fprintf(b, "  %d framework routes: %d resolved (%.1f%%), %d not\n",
			m.Stats.Routes, resolved, float64(resolved)*100/float64(m.Stats.Routes), m.Stats.RoutesUnresolved)
	}

	if m.Stats.Utility > 0 {
		fmt.Fprintf(b, "  %d nodes marked utility\n", m.Stats.Utility)
	}

	fmt.Fprintf(b, "  %d islands, %d nodes no entry point reaches\n", m.Stats.Islands, m.Stats.Detached)
	fmt.Fprintf(b, "  built in %dms\n", m.Stats.BuildMillis)
}

// writeIslands lists the detached subsystems, besides the main graph.
func (m *Map) writeIslands(b *strings.Builder, limit int) {
	islands := m.Islands()
	if len(islands) > 1 {
		shown := capped(islands[1:], limit)

		fmt.Fprintf(b, "\nDetached islands (%d besides the main graph):\n", len(islands)-1)

		idx := m.NodeIndex()

		for i := range shown {
			isl := &shown[i]

			live := ""
			if isl.Reachable {
				live = " [reachable]"
			}

			fmt.Fprintf(b, "  island %d: %d nodes%s, rooted at %s\n",
				isl.ID, len(isl.Nodes), live, strings.Join(describeAll(idx, trim(isl.Roots, 3)), ", "))
		}
	}
}

// writeHubs prints the most depended-on nodes, application code and utility
// apart.
func (m *Map) writeHubs(b *strings.Builder, limit int) {
	in := m.InDegree()

	// Two rankings, because one is unreadable. Infrastructure outranks everything
	// — on a real workspace the top twelve were all of it — so a single list
	// answers "what is the logging component" every time. Splitting gives the
	// question people actually asked, and keeps the other answer rather than
	// hiding it.
	app := m.HubsWhere(limit, func(n *Node) bool { return !n.Utility })
	if len(app) > 0 {
		heading := "Most depended on"
		if m.Stats.Utility > 0 {
			heading += " (utility excluded)"
		}

		fmt.Fprintf(b, "\n%s (%d):\n", heading, len(app))

		for i := range app {
			fmt.Fprintf(b, "  %5d  %s\n", in[app[i].ID], describe(&app[i]))
		}
	}

	if util := m.HubsWhere(limit, func(n *Node) bool { return n.Utility }); len(util) > 0 {
		fmt.Fprintf(b, "\nMost depended on, utility (%d):\n", len(util))

		for i := range util {
			fmt.Fprintf(b, "  %5d  %s\n", in[util[i].ID], describe(&util[i]))
		}
	}
}

// writeCycles lists the dependency cycles, largest first.
func (m *Map) writeCycles(b *strings.Builder, limit int) {
	cycles := m.Cycles()
	if len(cycles) > 0 {
		shown := capped(cycles, limit)

		fmt.Fprintf(b, "\nCycles (%d, largest first):\n", len(cycles))

		for _, c := range shown {
			fmt.Fprintf(b, "  %d nodes: %s\n", len(c), strings.Join(trim(c, 6), " -> "))
		}
	}
}

// writeOrphans lists the functions nothing references.
func (m *Map) writeOrphans(b *strings.Builder, limit int) {
	orphans := m.Orphans()
	if len(orphans) > 0 {
		shown := capped(orphans, limit)

		// Utility is tagged here as well as in the hub list. Infrastructure is
		// routinely unreferenced and correctly so — a Java stub exists to be
		// method-checked and is never called, a wrapper is reached only through
		// code the resolver could not follow — so an untagged list reads as a much
		// longer dead-code report than the codebase deserves.
		util := 0

		for i := range orphans {
			if orphans[i].Utility {
				util++
			}
		}

		note := ""
		if util > 0 {
			note = fmt.Sprintf("; %d of them utility", util)
		}

		fmt.Fprintf(b, "\nUnreferenced (%d — candidates, not a verdict%s; see unresolved count above):\n",
			len(orphans), note)

		for i := range shown {
			mark := ""
			if shown[i].Utility {
				mark = "  [utility]"
			}

			fmt.Fprintf(b, "  %s%s\n", describe(&shown[i]), mark)
		}
	}
}

func describe(n *Node) string {
	if n.Kind == KindFunction {
		return fmt.Sprintf("%s:%d %s()", n.File, n.Line+1, n.Name)
	}

	if n.File != "" {
		return n.File
	}

	return n.Name
}

// describeAll maps node ids back to something a reader can act on. An id that is
// not a node is a trim marker and passes straight through.
func describeAll(idx map[string]*Node, ids []string) []string {
	out := make([]string, 0, len(ids))

	for _, id := range ids {
		n, ok := idx[id]
		if !ok {
			out = append(out, id)

			continue
		}

		out = append(out, describe(n))
	}

	return out
}

func trim(items []string, most int) []string {
	if len(items) <= most {
		return items
	}

	out := append([]string{}, items[:most]...)

	return append(out, fmt.Sprintf("… +%d more", len(items)-most))
}
