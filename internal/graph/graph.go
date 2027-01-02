// Package graph provides structured graph types and renderers.
package graph

import (
	"cmp"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Edge represents a directed edge between two nodes.
type Edge struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Dashed bool   `json:"dashed,omitempty"`

	// FromFile and ToFile are the files the two ends stand for, when they stand
	// for one: with the label, a node's identity. Two folders' Application.cfc
	// carry one label and are two nodes.
	FromFile string `json:"-"`
	ToFile   string `json:"-"`
}

// Graph represents a directed graph with labelled nodes and edges.
type Graph struct {
	Direction string `json:"direction"` // "TD" or "LR"
	Edges     []Edge `json:"edges"`
}

// Mermaid renders the graph as a Mermaid diagram string.
func (g *Graph) Mermaid() string {
	dir := g.Direction
	if dir == "" {
		dir = "LR"
	}

	var lines []string

	lines = append(lines, "graph "+dir)
	seen := make(map[string]bool)
	ids := nodeIDs{of: make(map[string]string), used: make(map[string]bool)}

	for _, e := range g.shown() {
		key := e.From + "|" + e.To
		if seen[key] {
			continue
		}

		seen[key] = true

		arrow := "-->"
		if e.Dashed {
			arrow = "-.->"
		}

		lines = append(lines, fmt.Sprintf("    %s[\"%s\"] %s %s[\"%s\"]", ids.id(e.From), escapeMermaid(e.From), arrow, ids.id(e.To), escapeMermaid(e.To)))
	}

	return strings.Join(lines, "\n")
}

// DOT renders the graph in Graphviz DOT format.
func (g *Graph) DOT() string {
	dir := "LR"
	if g.Direction == "TD" || g.Direction == "TB" {
		dir = "TB"
	}

	var lines []string

	lines = append(lines, "digraph {", fmt.Sprintf("    rankdir=%s;", dir))
	seen := make(map[string]bool)

	for _, e := range g.shown() {
		key := e.From + "|" + e.To
		if seen[key] {
			continue
		}

		seen[key] = true

		style := ""
		if e.Dashed {
			style = " [style=dashed]"
		}

		lines = append(lines, fmt.Sprintf("    \"%s\" -> \"%s\"%s;", escapeDOT(e.From), escapeDOT(e.To), style))
	}

	lines = append(lines, "}")

	return strings.Join(lines, "\n")
}

// shown is the edges with every label a reader can tell from the others: one
// that stands for several files says which folder each is in.
func (g *Graph) shown() []Edge {
	files := make(map[string]map[string]bool)

	add := func(label, file string) {
		if file == "" {
			return
		}

		if files[label] == nil {
			files[label] = make(map[string]bool, 1)
		}

		files[label][filepath.ToSlash(file)] = true
	}

	for i := range g.Edges {
		add(g.Edges[i].From, g.Edges[i].FromFile)
		add(g.Edges[i].To, g.Edges[i].ToFile)
	}

	above := make(map[string]string)

	for label, of := range files {
		if len(of) > 1 {
			above[label] = commonFolder(slices.Collect(maps.Keys(of)))
		}
	}

	name := func(label, file string) string {
		top, ambiguous := above[label]
		if !ambiguous || file == "" {
			return label
		}

		return label + " in " + cmp.Or(strings.TrimPrefix(folderOf(filepath.ToSlash(file)), top), "./")
	}

	out := slices.Clone(g.Edges)
	for i := range out {
		out[i].From = name(out[i].From, out[i].FromFile)
		out[i].To = name(out[i].To, out[i].ToFile)
	}

	return out
}

// folderOf is a slash path up to and including its last slash.
func folderOf(file string) string {
	return file[:strings.LastIndexByte(file, '/')+1]
}

// commonFolder is the longest folder every file is in.
func commonFolder(files []string) string {
	top := folderOf(files[0])

	for _, f := range files[1:] {
		for !strings.HasPrefix(f, top) {
			top = folderOf(strings.TrimSuffix(top, "/"))
		}
	}

	return top
}

// nodeIDs hands out one Mermaid identifier per label.
type nodeIDs struct {
	of   map[string]string
	used map[string]bool
}

// id is label's identifier: [nodeID] maps a-b and a_b alike, so a second label
// that would take one already given gets a number of its own.
func (n *nodeIDs) id(label string) string {
	if id, ok := n.of[label]; ok {
		return id
	}

	base := nodeID(label)
	id := base

	for i := 2; n.used[id]; i++ {
		id = base + "_" + strconv.Itoa(i)
	}

	n.of[label], n.used[id] = id, true

	return id
}

// mermaidWords are the words Mermaid does not read as a node's identifier.
var mermaidWords = []string{
	"call", "class", "classdef", "click", "default", "direction", "end", "flowchart",
	"graph", "href", "interpolate", "linkstyle", "style", "subgraph",
}

// nodeID turns a node label into a Mermaid node identifier.
//
// Everything outside [A-Za-z0-9_] is replaced, rather than the handful of
// characters this used to list. Mermaid reads several of the others as shape
// delimiters, so leaving them in produced a diagram that would not render at
// all: every dependency label carries a "(line N)" suffix, and an ID like
// UserService_cfc_(line_0) ends at the "(", leaving the ["label"] that follows
// it as a syntax error. The label itself was already escaped by
// [escapeMermaid]; only the identifier was not.
func nodeID(name string) string {
	var b strings.Builder

	b.Grow(len(name))

	for _, c := range name {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_':
			b.WriteRune(c)
		default:
			b.WriteByte('_')
		}
	}

	// A label made entirely of punctuation would otherwise yield an empty
	// identifier, which is a syntax error rather than an unnamed node.
	if b.Len() == 0 {
		return "node"
	}

	if slices.Contains(mermaidWords, strings.ToLower(b.String())) {
		return b.String() + "_"
	}

	return b.String()
}

var (
	mermaidEscaper = strings.NewReplacer(
		`"`, `#quot;`, `[`, `#lsqb;`, `]`, `#rsqb;`, `#`, `#35;`,
		`:`, `#colon;`, `-`, `#45;`, `(`, `#40;`, `)`, `#41;`,
		`{`, `#123;`, `}`, `#125;`, `;`, `#59;`, `>`, `#gt;`, `<`, `#lt;`,
	)
	dotEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`)
)

func escapeMermaid(s string) string {
	return mermaidEscaper.Replace(s)
}

func escapeDOT(s string) string {
	return dotEscaper.Replace(s)
}
