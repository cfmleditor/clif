package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/graph"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/refs"
	"github.com/cfmleditor/clif/internal/vfs"
)

// RefResult holds all references to a target.
type RefResult struct {
	Target string `json:"target"`
	// Files is how many CFML files the search covered. It was declared and
	// never assigned, so every response reported 0 - including ones that
	// returned references, which made the field read as a failed scan.
	Files int          `json:"filesScanned"`
	Refs  []refs.Entry `json:"refs"`
}

func cmdRefs(args []string) {
	format := "json"

	var filteredArgs []string

	for _, a := range args {
		switch a {
		case "--mermaid":
			format = "mermaid"
		default:
			filteredArgs = append(filteredArgs, positional(a, refsUsage))
		}
	}

	args = filteredArgs

	if len(args) < 2 {
		fmt.Fprint(os.Stderr, refsUsage)
		os.Exit(1)
	}

	target := args[0]
	dirs := args[1:]

	// An empty target is what an editor sends when there is no symbol under the
	// cursor. Searching for it scans nothing and reports {"refs": null}, which
	// reads as "no references found" rather than "you selected nothing".
	if strings.TrimSpace(target) == "" {
		fmt.Fprintf(os.Stderr, "error: no component or function name given (no symbol at the cursor?)\n")
		os.Exit(1)
	}

	requirePaths(dirs)

	fsys := vfs.OS{}

	files, unread := collectReadable(fsys, dirs)
	if len(files) == 0 {
		fmt.Fprintf(os.Stderr, "no CFML files found under %s\n", strings.Join(dirs, ", "))
		os.Exit(1)
	}

	resolver, resolverFor := workspaceResolver(dirs, files)

	// Searched by absolute path, as the index holds them, and reported as the
	// directories were typed.
	entries, scanned := refs.FindTarget(fsys, absolutePaths(dirs), target, resolver, resolverFor)

	entries = append(entries, routeReferences(fsys, absolutePaths(dirs), target)...)

	typed := typedNames(files)

	for i := range entries {
		if f, ok := typed[entries[i].File]; ok {
			entries[i].File = f
		}
	}

	if entries == nil {
		entries = []refs.Entry{} // a list with nothing in it, not null
	}

	result := RefResult{
		Target: target,
		Files:  scanned,
		Refs:   entries,
	}

	switch format {
	case "mermaid":
		printMermaidRefs(target, entries)
	default:
		writeJSONOrExit(result)
	}

	failUnread("searched", unread, len(files))
}

// routeReferences is the framework routes under paths to any controller's action
// called target: a controller's functions are called by no code, and a search
// that finds no call of one reads as if nothing used it.
func routeReferences(fsys vfs.FS, paths []string, target string) []refs.Entry {
	if strings.Contains(target, ".") {
		return nil
	}

	root, err := absoluteGraphRoot(paths)
	if err != nil {
		return nil
	}

	configs, _, files := routeScanSetup(fsys, root, paths, true)

	var out []refs.Entry

	for _, file := range files {
		routes := configs.For(file).Routes
		if routes == nil || !routes.Config.Enabled() {
			continue
		}

		text, err := vfs.ReadString(fsys, file)
		if err != nil {
			continue
		}

		text, isText := cfpath.AsTextString(text)
		if !isText {
			continue
		}

		uses := routes.UsesOf(file, text, target)
		if len(uses) == 0 {
			continue
		}

		parsed := parser.Parse(cfpath.ToURI(file), text)
		lines := parser.NewLineTable(text)

		for i := range uses {
			use := &uses[i]

			line := lines.LineOf(use.Start)
			if start, _ := lines.Start(line); parsed.InComment(text, line, use.Start-start) {
				continue
			}

			out = append(out, refs.Entry{
				File: file, Function: parsed.FuncScopeAt(line).Name, Call: use.Text, Component: use.Component,
				Line: conv.Uint32(line), Resolved: true,
			})
		}
	}

	return out
}

// noCFMLFound says that a run over the paths given had nothing to look at.
const noCFMLFound = "no CFML files found under %s\n"

// collectReadable is the CFML files under paths, and how many of them, or of
// the folders on the way, cannot be read: each is named on stderr, since the
// answer lacks what it holds.
func collectReadable(fsys vfs.FS, paths []string) (files []string, unread int) {
	files, err := cfpath.CollectWithErrors(fsys, paths, cfpath.IsCFMLFile)
	if err != nil {
		if joined, ok := err.(interface{ Unwrap() []error }); ok {
			for _, e := range joined.Unwrap() {
				unread++

				fmt.Fprintf(os.Stderr, "  skip %v\n", e)
			}
		} else {
			unread++

			fmt.Fprintf(os.Stderr, "  skip %v\n", err)
		}
	}

	for _, f := range files {
		if err := vfs.CheckRegular(f); err != nil {
			unread++

			fmt.Fprintf(os.Stderr, "  skip %s: %v\n", f, err)
		}
	}

	return files, unread
}

// failUnread ends a command, once it has answered, when unread of its files
// could not be read.
func failUnread(done string, unread, files int) {
	if unread > 0 {
		fatalf("not everything was %s: %d of %d files could not be read\n", done, unread, files)
	}
}

// typedNames is each of files as it was given, by its absolute path.
func typedNames(files []string) map[string]string {
	typed := make(map[string]string, len(files))
	for i, abs := range absolutePaths(files) {
		typed[abs] = files[i]
	}

	return typed
}

// requirePaths ends the command when a path it was given does not exist. The
// walk skips what it cannot read, so a mistyped directory was searched as an
// empty one: alone it read as "nothing found", and beside a good one the
// answer was silently partial.
func requirePaths(paths []string) {
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			fatalf("error: cannot search %s: %v\n", p, err)
		}
	}
}

func printMermaidRefs(target string, entries []refs.Entry) {
	g := graph.Graph{Direction: "LR"}

	for i := range entries {
		ref := &entries[i]

		from := fmt.Sprintf("%s:%d", filepath.ToSlash(ref.File), ref.Line+1)
		if ref.Function != "" {
			from += "::" + ref.Function
		}

		g.Edges = append(g.Edges, graph.Edge{From: from, To: target, Dashed: !ref.Resolved})
	}

	if len(entries) == 0 {
		fmt.Println("%% nothing refers to " + target)
	}

	fmt.Println(g.Mermaid())
}
