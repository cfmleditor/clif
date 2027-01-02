package main

import (
	"bufio"
	"cmp"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/cfmleditor/clif/internal/codemap"
	cflog "github.com/cfmleditor/clif/internal/log"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/route"
	"github.com/cfmleditor/clif/internal/vfs"
)

const routesUsage = `usage: clif routes [options] <dir> [...]

Report the framework routes found in a workspace and what they resolve to,
including convention routes from .clif.json / framework presets and declarative
HTTP routes (ColdBox Router.cfc, Taffy @taffy_uri, native CFML REST).

  --format <f>   text (default), md, json
  --out <file>   write here instead of stdout
  --unresolved   list only the routes that resolved to nothing
  --match <q>    match an HTTP route query (e.g. "GET /api/users/42") against declarative routes
  --json         shorthand for --format json
  --limit <n>    routes listed per group, 0 for all (default 5)
  --quiet        no progress on stderr

The md report is the one to keep: it groups what did not resolve by shape
and by leading segments, says which prefixes resolve elsewhere, and cites
every site, so it can be committed beside the config or handed to whoever
knows the framework.

A route resolving to nothing is not always a defect: these attributes and
functions carry panel ids and runtime expressions too. What matters is
whether a *shape* of route is missing, which is what the grouping shows.
`

type routeFinding struct {
	Route   string   `json:"route"`
	Source  string   `json:"source"`
	Name    string   `json:"name"`
	File    string   `json:"file"`
	Line    uint32   `json:"line"`
	Targets []string `json:"targets,omitempty"`
}

type declarativeRouteFinding struct {
	Framework string `json:"framework"`
	Method    string `json:"http"`
	Pattern   string `json:"pattern"`
	Handler   string `json:"handler,omitempty"`
	Action    string `json:"action,omitempty"`
	File      string `json:"file"`
	Line      int    `json:"line"`
	Target    string `json:"target,omitempty"`
	Resolved  bool   `json:"resolved"`
}

type routeScanResult struct {
	resolved    []routeFinding
	unresolved  []routeFinding
	declarative []declarativeRouteFinding
	scanned     int
}

func cmdRoutes(args []string) {
	var (
		onlyUnresolved bool
		format         = "text"
		outPath        string
		matchQuery     string
		quiet          bool
		limit          = 5
		paths          []string
	)

	for i := 0; i < len(args); i++ {
		value := func() string {
			if i+1 >= len(args) {
				fatalf("%s needs a value\n\n%s", args[i], routesUsage)
			}

			i++

			return args[i]
		}

		switch a := args[i]; a {
		case "--unresolved":
			onlyUnresolved = true
		case "--json":
			format = "json"
		case "--format":
			format = value()
		case "--out":
			outPath = value()
		case "--match":
			matchQuery = value()
		case "--quiet":
			quiet = true
		case "--limit":
			n := value()

			v, err := strconv.Atoi(n)
			if err != nil || v < 0 {
				fatalf("bad --limit %q\n", n)
			}

			limit = v
		case "-h", "--help":
			fmt.Fprint(os.Stderr, routesUsage)

			return
		default:
			if strings.HasPrefix(a, "-") {
				fatalf("unknown option %q\n\n%s", a, routesUsage)
			}

			paths = append(paths, a)
		}
	}

	if len(paths) == 0 {
		fmt.Fprint(os.Stderr, routesUsage)
		os.Exit(1)
	}

	switch format {
	case "json", "md", "markdown", "text":
	default:
		fatalf("unknown format %q (want text, md or json)\n", format)
	}

	requirePaths(paths)

	res := scanRoutes(paths, quiet)
	if matchQuery != "" {
		res.declarative = filterDeclarativeMatches(res.declarative, matchQuery)
		res.resolved = nil
		res.unresolved = nil
		res.scanned = 0
	}

	if err := writeRoutesOutput(outPath, format, matchQuery, onlyUnresolved, limit, &res); err != nil {
		fatalf("%v\n", err)
	}

	if outPath != "" && !quiet {
		fmt.Fprintf(os.Stderr, "Wrote %s (%d unresolved of %d routes, %d declarative)\n",
			outPath, len(res.unresolved), res.scanned, len(res.declarative))
	}
}

func writeRoutesOutput(outPath, format, matchQuery string, onlyUnresolved bool, limit int, res *routeScanResult) (retErr error) {
	out := os.Stdout

	if outPath != "" {
		file, err := os.Create(outPath)
		if err != nil {
			return fmt.Errorf("creating %s: %w", outPath, err)
		}

		defer func() {
			if cerr := file.Close(); cerr != nil && retErr == nil {
				retErr = fmt.Errorf("closing %s: %w", outPath, cerr)
			}
		}()

		out = file
	}

	w := bufio.NewWriter(out)

	var err error

	switch format {
	case "json":
		resolved := res.resolved
		declarative := res.declarative

		if onlyUnresolved {
			resolved = []routeFinding{}
			declarative = slices.DeleteFunc(slices.Clone(declarative), func(d declarativeRouteFinding) bool { return d.Resolved })
		}

		// A script reads these as lists: an empty one is [], never null.
		payload := map[string]any{
			"scanned":    res.scanned,
			"resolved":   append([]routeFinding{}, resolved...),
			"unresolved": append([]routeFinding{}, res.unresolved...),
		}
		if matchQuery != "" {
			payload["match"] = matchQuery
			if declarative == nil {
				payload["declarative"] = []declarativeRouteFinding{}
			} else {
				payload["declarative"] = declarative
			}
		} else if len(declarative) > 0 {
			payload["declarative"] = declarative
		}

		err = writeJSON(w, payload)
	case "md", "markdown":
		err = writeRouteMarkdown(w, res.resolved, res.unresolved, res.declarative, res.scanned, onlyUnresolved, limit)
	case "text":
		if matchQuery != "" && len(res.declarative) == 0 {
			_, err = fmt.Fprintf(w, "No declarative routes matched %q\n", matchQuery)
		} else {
			err = writeRouteText(w, res.resolved, res.unresolved, res.declarative, res.scanned, onlyUnresolved, limit)
		}
	}

	if err != nil {
		return err
	}

	if err := w.Flush(); err != nil {
		return fmt.Errorf("writing output: %w", err)
	}

	return nil
}

// scanRoutes walks the workspace once, resolving every convention and
// declarative route it finds under the config that governs each file.
func scanRoutes(paths []string, quiet bool) routeScanResult {
	// One cache shared by every config's resolver; see buildGraph.
	fsys := vfs.CacheMetadata(vfs.OS{})

	root, err := absoluteGraphRoot(paths)
	if err != nil {
		fatalf("%v\n", err)
	}

	configs, scanRoots, files := routeScanSetup(fsys, root, paths, quiet)

	var (
		mu          sync.Mutex
		wg          sync.WaitGroup
		resolved    []routeFinding
		unresolved  []routeFinding
		declarative []declarativeRouteFinding
		scanned     int
	)

	sem := make(chan struct{}, 8)

	for _, f := range files {
		wg.Add(1)

		sem <- struct{}{}

		go func(file string) {
			defer wg.Done()
			defer func() { <-sem }()

			var (
				res, unres []routeFinding
				decl       []declarativeRouteFinding
			)

			cflog.Guard(nil, "route scan panic", func() {
				res, unres, decl = scanFileRoutes(fsys, root, scanRoots, file, configs.For(file))
			}, cflog.String("file", file))

			if len(res) == 0 && len(unres) == 0 && len(decl) == 0 {
				return
			}

			mu.Lock()

			scanned += len(res) + len(unres)
			resolved = append(resolved, res...)
			unresolved = append(unresolved, unres...)
			declarative = append(declarative, decl...)

			mu.Unlock()
		}(f)
	}

	wg.Wait()

	sortRouteFindings(unresolved)
	sortRouteFindings(resolved)
	sortDeclarativeRoutes(declarative)

	return routeScanResult{
		resolved:    resolved,
		unresolved:  unresolved,
		declarative: declarative,
		scanned:     scanned,
	}
}

func scanFileRoutes(fsys vfs.FS, root string, scanRoots []string, file string, cfg codemap.FileConfig) (resolved, unresolved []routeFinding, declarative []declarativeRouteFinding) {
	hasConvention := cfg.Routes != nil && cfg.Routes.Config.Enabled()
	isCFC := strings.EqualFold(filepath.Ext(file), ".cfc")

	if !hasConvention && !isCFC {
		return nil, nil, nil
	}

	data, err := fsys.ReadFile(file)
	if err != nil {
		return nil, nil, nil
	}

	data, isText := cfpath.AsText(data)
	if !isText {
		return nil, nil, nil
	}

	rel := relSlash(root, file)
	text := string(data)

	if hasConvention {
		resolved, unresolved = scanConventionRoutes(root, file, rel, text, cfg.Routes)
	}

	if isCFC {
		declared := route.ScanDeclarativeRoutes(file, text)
		if len(declared) > 0 {
			base := routerWorkspaceDir(file, scanRoots, root)

			declarative = make([]declarativeRouteFinding, 0, len(declared))
			for i := range declared {
				declarative = append(declarative, resolveDeclarativeRoute(root, base, scanRoots, file, rel, &declared[i], cfg))
			}
		}
	}

	return resolved, unresolved, declarative
}

func relSlash(root, path string) string {
	if r, err := filepath.Rel(root, path); err == nil {
		return filepath.ToSlash(r)
	}

	return filepath.ToSlash(path)
}

func scanConventionRoutes(root, file, rel, text string, resolver *route.Resolver) (resolved, unresolved []routeFinding) {
	refs := route.Scan(text, &resolver.Config)
	for i := range refs {
		ref := &refs[i]
		if !resolver.Follows(file, ref) {
			continue
		}

		finding := routeFinding{
			Route: ref.Value, Source: string(ref.Source), Name: ref.Name,
			File: rel, Line: ref.Line + 1,
		}

		ts := resolver.ResolveFrom(file, ref)

		for i := range ts {
			t := &ts[i]

			if t.Kind == route.KindController {
				finding.Targets = append(finding.Targets, t.Component+"."+t.Method+"()")
			} else {
				finding.Targets = append(finding.Targets, relSlash(root, t.Path))
			}
		}

		if len(finding.Targets) > 0 {
			resolved = append(resolved, finding)
		} else {
			unresolved = append(unresolved, finding)
		}
	}

	return resolved, unresolved
}

func resolveDeclarativeRoute(root, base string, scanRoots []string, file, rel string, dr *route.DeclarativeRoute, cfg codemap.FileConfig) declarativeRouteFinding {
	f := declarativeRouteFinding{
		Framework: dr.Framework,
		Method:    dr.Method,
		Pattern:   dr.Pattern,
		Handler:   dr.Handler,
		Action:    dr.Action,
		File:      rel,
		Line:      dr.Line + 1,
	}

	if dr.Framework != "coldbox" {
		f.Resolved = true
		if dr.Action != "" {
			f.Target = rel + "#" + dr.Action + "()"
		} else {
			f.Target = rel
		}

		return f
	}

	if dr.Handler == "" || cfg.Resolver == nil {
		return f
	}

	targetPath := cfg.Resolver.RouteHandler(file, dr.Handler, base)
	if owner := routerWorkspaceDir(targetPath, scanRoots, ""); targetPath == "" || owner != "" && owner != base {
		return f
	}

	tr := relSlash(root, targetPath)

	if dr.Action == "" {
		f.Target = tr
		f.Resolved = true

		return f
	}

	// An action may be inherited.
	if fn := cfg.Resolver.LookupFuncWithExtends(targetPath, dr.Action); fn != nil {
		f.Target = tr + "#" + fn.Name + "()"
		f.Resolved = true

		return f
	}

	f.Target = tr

	return f
}

func filterDeclarativeMatches(list []declarativeRouteFinding, query string) []declarativeRouteFinding {
	raw := make([]route.DeclarativeRoute, len(list))
	for i := range list {
		raw[i] = route.DeclarativeRoute{
			Framework: list[i].Framework,
			Method:    list[i].Method,
			Pattern:   list[i].Pattern,
			Handler:   list[i].Handler,
			Action:    list[i].Action,
			File:      list[i].File,
			Line:      i, // index back into list
		}
	}

	matched := route.MatchDeclarativeRoute(raw, query)
	out := make([]declarativeRouteFinding, 0, len(matched))

	for i := range matched {
		out = append(out, list[matched[i].Line])
	}

	return out
}

func sortDeclarativeRoutes(list []declarativeRouteFinding) {
	sort.Slice(list, func(i, j int) bool {
		a, b := &list[i], &list[j]

		return cmp.Or(
			cmp.Compare(a.Pattern, b.Pattern),
			cmp.Compare(a.Method, b.Method),
			cmp.Compare(a.Framework, b.Framework),
			cmp.Compare(a.File, b.File),
			cmp.Compare(a.Line, b.Line),
			cmp.Compare(a.Handler, b.Handler),
			cmp.Compare(a.Action, b.Action),
		) < 0
	})
}

func sortRouteFindings(findings []routeFinding) {
	sort.Slice(findings, func(i, j int) bool {
		a, b := &findings[i], &findings[j]

		return cmp.Or(
			cmp.Compare(a.Route, b.Route),
			cmp.Compare(a.File, b.File),
			cmp.Compare(a.Line, b.Line),
			cmp.Compare(a.Source, b.Source),
			cmp.Compare(a.Name, b.Name),
		) < 0
	})
}

func routerWorkspaceDir(file string, scanRoots []string, fallback string) string {
	var best string

	for _, r := range scanRoots {
		if _, ok := cfpath.Under(file, r); ok && len(r) > len(best) {
			best = r
		}
	}

	if best != "" {
		return best
	}

	return fallback
}

func routeScanSetup(fsys vfs.FS, root string, paths []string, quiet bool) (configs *configSet, scanRoots, files []string) {
	f := graphFlags{paths: paths, quiet: quiet}

	roots, fallback, shared, _ := routeWorkspace(fsys, root, &f)

	configs = newConfigSet(fsys, shared, &fallback)
	seedRootConfig(fsys, configs, root, &fallback)
	configs.preload(roots)

	files = cfpath.CollectCFML(fsys, roots)

	// The workspace is not indexed for this, only what a route needs, as it
	// needs it. Which modules there are is asked of the index, so the files
	// that say so go in first.
	var modules []string

	for _, file := range files {
		if strings.EqualFold(filepath.Base(file), "ModuleConfig.cfc") {
			modules = append(modules, file)
		}
	}

	fallback.Resolver.IndexFiles(modules, nil)

	return configs, roots, files
}

// writeRouteText groups the findings by the leading segments of the route,
// which is what makes a missing *shape* visible: one unresolved route is usually
// noise, forty sharing a prefix is a rule the config does not have.
func writeRouteText(w io.Writer, resolved, unresolved []routeFinding, declarative []declarativeRouteFinding, scanned int, onlyUnresolved bool, limit int) error {
	var b strings.Builder

	fmt.Fprintf(&b, "%d routes found, %d resolved, %d not\n", scanned, len(resolved), len(unresolved))

	if scanned > 0 {
		fmt.Fprintf(&b, "  %.1f%% resolved\n", float64(len(resolved))*100/float64(scanned))
	}

	if scanned > 0 {
		bySource := map[string][2]int{}

		for i := range resolved {
			f := &resolved[i]

			c := bySource[f.Source]
			bySource[f.Source] = [2]int{c[0] + 1, c[1]}
		}

		for i := range unresolved {
			f := &unresolved[i]

			c := bySource[f.Source]
			bySource[f.Source] = [2]int{c[0], c[1] + 1}
		}

		kinds := make([]string, 0, len(bySource))
		for k := range bySource {
			kinds = append(kinds, k)
		}

		sort.Strings(kinds)

		b.WriteString("\nBy source:\n")

		for _, k := range kinds {
			c := bySource[k]
			fmt.Fprintf(&b, "  %-10s %5d resolved, %5d not\n", k, c[0], c[1])
		}
	}

	if !onlyUnresolved && len(resolved) > 0 {
		fmt.Fprintf(&b, "\nResolved, for example:\n")

		for i := range resolved {
			f := &resolved[i]

			if limit > 0 && i >= limit {
				break
			}

			fmt.Fprintf(&b, "  %s\n    -> %s\n", f.Route, strings.Join(f.Targets, "\n    -> "))
		}
	}

	if len(unresolved) > 0 {
		groups := map[string][]routeFinding{}

		for i := range unresolved {
			f := &unresolved[i]

			segs := strings.Split(f.Route, ".")
			key := segs[0]

			if len(segs) > 1 {
				key += "." + segs[1]
			}

			groups[key] = append(groups[key], *f)
		}

		keys := make([]string, 0, len(groups))
		for k := range groups {
			keys = append(keys, k)
		}

		sort.Slice(keys, func(i, j int) bool {
			if len(groups[keys[i]]) != len(groups[keys[j]]) {
				return len(groups[keys[i]]) > len(groups[keys[j]])
			}

			return keys[i] < keys[j]
		})

		fmt.Fprintf(&b, "\nUnresolved, grouped by leading segments:\n")

		for _, k := range keys {
			g := groups[k]
			fmt.Fprintf(&b, "\n  %-34s %d\n", k+".*", len(g))

			seen := map[string]bool{}
			shown := 0

			for i := range g {
				f := &g[i]

				if seen[f.Route] || (limit > 0 && shown >= limit) {
					continue
				}

				seen[f.Route] = true
				shown++

				fmt.Fprintf(&b, "      %s\n        %s:%d  (%s %s)\n", f.Route, f.File, f.Line, f.Source, f.Name)
			}
		}
	}

	writeDeclarativeText(&b, declarative, onlyUnresolved, limit)

	_, err := io.WriteString(w, b.String())

	return err
}

func writeDeclarativeText(b *strings.Builder, declarative []declarativeRouteFinding, onlyUnresolved bool, limit int) {
	if len(declarative) == 0 {
		return
	}

	resCount := 0

	for i := range declarative {
		if declarative[i].Resolved {
			resCount++
		}
	}

	unresCount := len(declarative) - resCount
	fmt.Fprintf(b, "\nDeclarative routes: %d found, %d resolved, %d not\n", len(declarative), resCount, unresCount)

	shown := 0

	for i := range declarative {
		d := &declarative[i]
		if onlyUnresolved && d.Resolved {
			continue
		}

		if limit > 0 && shown >= limit {
			break
		}

		shown++

		target := d.Target
		if !d.Resolved {
			switch {
			case target != "":
				target += " (missing action " + d.Action + ")"
			case d.Handler != "":
				target = "UNRESOLVED (" + d.Handler + "." + d.Action + ")"
			default:
				target = "UNRESOLVED"
			}
		}

		fmt.Fprintf(b, "  %-6s %-30s -> %s  (%s:%d, %s)\n", d.Method, d.Pattern, target, d.File, d.Line, d.Framework)
	}
}
