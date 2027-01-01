package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/cfmleditor/clif/internal/deps"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/frameworkapi"
	"github.com/cfmleditor/clif/internal/graph"
	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/vfs"
	"go.lsp.dev/uri"
)

// DepEdge is one dependency edge, attributed to the file it was found in.
//
// From and To are the graph's node labels, so they carry the resolved component
// and the line the dependency was written on. Dashed marks a dependency whose
// component could not be resolved to a file — the previous output had no way to
// express that, and reported resolvable and unresolvable dependencies alike.
type DepEdge struct {
	FromFile string `json:"fromFile"`
	From     string `json:"from"`
	To       string `json:"to"`
	Dashed   bool   `json:"dashed,omitempty"`
	// ToFile is the file To is in: its label has only the file's name, which
	// several folders may use.
	ToFile string `json:"toFile,omitempty"`

	sourceFile string // the file From is in: FromFile's, or one it depends on
	targetFile string // canonical file To is in, matching sourceFile's form
}

// DepResult holds the full dependency graph.
type DepResult struct {
	Files int       `json:"files"`
	Edges []DepEdge `json:"edges"`
}

func cmdDeps(args []string) {
	format := "json"

	var filteredArgs []string

	for _, a := range args {
		if a == "--mermaid" {
			format = "mermaid"

			continue
		}

		filteredArgs = append(filteredArgs, positional(a, depsUsage))
	}

	args = filteredArgs

	if len(args) == 0 {
		fmt.Fprint(os.Stderr, depsUsage)
		os.Exit(1)
	}

	requirePaths(args)

	fsys := vfs.OS{}

	files, unread := collectReadable(fsys, args)
	if len(files) == 0 {
		fmt.Fprintf(os.Stderr, "no CFML files found\n")
		os.Exit(1)
	}

	resolver, resolverFor := workspaceResolver(args, files)
	idx := resolver.Index

	var (
		edges = []DepEdge{}
		seen  = make(map[string]bool)
	)

	// Every path as the one it was given as.
	typed := typedNames(files)

	read := depsReader(resolverFor)

	for _, f := range files {
		for _, e := range depsForFile(f, resolverFor, idx, read) {
			key := f + "\x00" + e.From + "\x00" + e.To + "\x00" + e.FromFile + "\x00" + e.ToFile
			if seen[key] {
				continue
			}

			seen[key] = true

			if frameworkapi.IsStub(e.ToFile) {
				e.ToFile = "" // clif's bundled copy: no file to open
			}

			rawToFile := e.ToFile
			if name, ok := typed[e.ToFile]; ok {
				e.ToFile = name
			}

			edges = append(edges, DepEdge{
				FromFile: f, From: e.From, To: e.To, Dashed: e.Dashed, ToFile: e.ToFile,
				sourceFile: e.FromFile, targetFile: rawToFile,
			})
		}
	}

	result := DepResult{Files: len(files), Edges: edges}

	if format == "mermaid" {
		g := graph.Graph{Direction: "LR"}

		for i := range edges {
			e := &edges[i]
			g.Edges = append(g.Edges, graph.Edge{From: e.From, To: e.To, Dashed: e.Dashed, FromFile: e.sourceFile, ToFile: e.targetFile})
		}

		fmt.Println(g.Mermaid())
	} else {
		writeJSONOrExit(result)
	}

	failUnread("read", unread, len(files))
}

// depsReader parses the files a run's graphs reach, keeping the last few hundred:
// the graphs of one project keep walking through the same components.
func depsReader(resolverFor func(string) *resolve.Resolver) func(uri.URI) *parser.ParseResult {
	const kept = 512

	parsed := make(map[uri.URI]*parser.ParseResult, kept)

	return func(fileURI uri.URI) *parser.ParseResult {
		if pr, ok := parsed[fileURI]; ok {
			return pr
		}

		if len(parsed) >= kept {
			clear(parsed)
		}

		var pr *parser.ParseResult

		file := fileuri.Path(fileURI)
		if text, err := (vfs.OS{}).ReadFileString(file); err == nil {
			if text, isText := cfpath.AsTextString(text); isText {
				pr = resolverFor(file).ParseFile(file, text, resolve.DepsSpec())
			}
		}

		parsed[fileURI] = pr

		return pr
	}
}

// depsForFile builds the dependency graph rooted at one file, the same way
// clif.exportDeps does for a whole document (deps.BuildDocument) — so the CLI and
// the editor command answer with the same graph rather than each having their
// own idea of what a dependency is.
func depsForFile(path string, resolverFor func(string) *resolve.Resolver, idx *index.Index, read func(uri.URI) *parser.ParseResult) []graph.Edge {
	abs, _ := filepath.Abs(path)
	docURI := fileuri.To(abs)

	pr := read(docURI)
	if pr == nil {
		return nil
	}

	resolver := resolverFor(abs)

	result := deps.BuildDocument(&deps.Document{
		URI:       string(docURI),
		PR:        pr,
		Parse:     read,
		Index:     idx,
		Resolver:  resolver,
		Target:    resolver.ResolveCallTarget,
		Templates: resolver.TemplatesUsed,
	})

	return result.Graph.Edges
}
