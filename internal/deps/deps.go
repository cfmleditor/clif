// Package deps builds transitive dependency graphs for CFML components.
package deps

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/graph"
	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/resolve"
	"go.lsp.dev/uri"
)

// Index provides the subset of index operations needed for dependency tracing.
type Index interface {
	RefsForFile(fileURI uri.URI) []*parser.ComponentRef
	FunctionsForFile(fileURI uri.URI) []*parser.FunctionDef
}

// Resolver resolves component dot-paths to file paths.
type Resolver interface {
	ComponentPath(component, baseDir string) string
}

// Options configures the dependency graph generation.
type Options struct {
	DocURI   string
	FuncName string                // optional: scope to a specific function
	Calls    []parser.CallSite     // function-level calls (from FuncCalls)
	Refs     []parser.ComponentRef // file-level refs (fallback when Calls is empty)
	Index    Index
	Resolver Resolver

	// LoadCalls returns the calls made inside funcName in the given file, and
	// the refs that resolve those calls' receivers. It is what lets
	// buildFromCalls walk past the first hop: the Index stores definitions and
	// refs, never call sites, so there is nothing there to continue from.
	//
	// Refs come back alongside the calls rather than being read from the Index
	// because a receiver may be a function-local `var x = new Foo()`, which is
	// not a file-level ComponentRef and so never reaches the index at all.
	//
	// Leaving it nil keeps the previous behaviour: one hop, then stop.
	LoadCalls func(fileURI uri.URI, funcName string) ([]parser.CallSite, []parser.ComponentRef)

	// Target follows a call made in a file as the unresolved report does. Nil,
	// or a call it cannot follow, leaves the call to its receiver's ref.
	Target func(fileURI uri.URI, call *parser.CallSite) resolve.CallTarget

	// Parts is what the start needs besides its calls, and LoadParts the same of
	// a function or, for no name, a file the walk reaches.
	Parts     []Part
	LoadParts func(fileURI uri.URI, funcName string) []Part

	MaxDepth int
}

// Part is something a file needs that is no call: its base component, a
// template it includes, a component it creates or declares a variable to be.
type Part struct {
	Label string // the file's name, or the component as written when File is ""
	File  string
	Where string // "line 3", or "extends"

	// IfNew leaves the part out where a call from the same place already leads
	// to its file: the `new Svc()` of `new Svc().go()`.
	IfNew bool
}

// Result holds the dependency graph output.
type Result struct {
	Graph graph.Graph
}

// Build generates a transitive dependency graph.
// If Calls is provided, traces function-level dependencies.
// Otherwise falls back to component-level refs.
func Build(opts *Options) Result {
	filePath := fileuri.From(opts.DocURI)
	baseDir := filepath.Dir(filePath)

	maxDepth := opts.MaxDepth
	if maxDepth <= 0 {
		maxDepth = 10
	}

	startLabel := filepath.Base(filePath)
	if opts.FuncName != "" {
		startLabel += "::" + opts.FuncName
	}

	var edges []graph.Edge

	seen := make(map[string]bool)
	seen[depSeenKey(filePath, opts.FuncName)] = true

	if len(opts.Calls) > 0 || len(opts.Parts) > 0 {
		edges = buildFromCalls(opts, startLabel, baseDir, maxDepth, seen)
	} else {
		edges = buildFromRefs(opts, startLabel, baseDir, maxDepth, seen)
	}

	return Result{Graph: graph.Graph{Direction: "LR", Edges: edges}}
}

func depSeenKey(path, funcName string) string {
	return strings.ToLower(filepath.Clean(path)) + "::" + strings.ToLower(funcName)
}

// buildFromCalls traces function-level dependencies using CallSite data.
func buildFromCalls(opts *Options, startLabel, baseDir string, maxDepth int, seen map[string]bool) []graph.Edge {
	// baseDir travels with each node. It is what ComponentPath resolves a
	// component against — relative paths and the governing Application.cfc both
	// depend on it — and carrying the *start* file's directory through the whole
	// traversal meant every transitive hop was resolved as though it lived
	// beside the file the graph started from. Dependencies one hop out in
	// another directory came back unresolved and were drawn as dashed edges.
	type node struct {
		label   string
		file    string
		calls   []parser.CallSite
		refs    []parser.ComponentRef
		parts   []Part
		baseDir string
	}

	var edges []graph.Edge

	// The refs for the file the calls came from, used to resolve a scope-
	// qualified receiver. Options.Refs cannot be relied on here: its only
	// caller fills it *instead of* Calls, never alongside, so it is empty in
	// exactly the case this function runs. Reading them from the index keeps
	// the resolution working regardless of how the caller populated Options.
	startRefs := opts.Refs
	if len(startRefs) == 0 && opts.Index != nil {
		startRefs = derefRefs(opts.Index.RefsForFile(uri.URI(opts.DocURI)))
	}

	queue := []node{{label: startLabel, file: fileuri.From(opts.DocURI), calls: opts.Calls, refs: startRefs, parts: opts.Parts, baseDir: baseDir}}

	for depth := 0; depth < maxDepth && len(queue) > 0; depth++ {
		var next []node

		for j := range queue {
			current := &queue[j]

			for _, callee := range calleesOf(opts, current.file, current.calls, current.refs, current.parts) {
				resolved := callee.file

				// The node the edge points at and the node any onward edge
				// starts from have to be the same string, or the rendered graph
				// is a set of disconnected pairs instead of a path — the target
				// carried a " (line N)" suffix that the queued child's label
				// did not.
				target := callee.label + " (" + callee.where + ")"

				edges = append(edges, graph.Edge{
					From:     current.label,
					To:       target,
					Dashed:   resolved == "",
					FromFile: current.file,
					ToFile:   resolved,
				})

				if resolved == "" {
					continue
				}

				targetKey := depSeenKey(resolved, callee.function)
				if seen[targetKey] {
					continue
				}

				seen[targetKey] = true

				// Get calls for the target function from the index
				targetURI := fileuri.To(resolved)
				targetCalls, targetRefs := getFuncCalls(opts, targetURI, callee.function)

				var parts []Part
				if opts.LoadParts != nil {
					parts = opts.LoadParts(targetURI, callee.function)
				}

				if len(targetCalls) == 0 && len(parts) == 0 {
					continue
				}

				if len(targetRefs) == 0 && opts.Index != nil {
					targetRefs = derefRefs(opts.Index.RefsForFile(targetURI))
				}

				next = append(next, node{
					label:   target,
					file:    resolved,
					calls:   targetCalls,
					refs:    targetRefs,
					parts:   parts,
					baseDir: filepath.Dir(resolved),
				})
			}
		}

		queue = next
	}

	return edges
}

// callee is what a call depends on: the function, and the file it is in when
// that is known.
type callee struct {
	label, file, function string

	where string // where it is needed, as the label says it
}

// calleesOf is what code in file depends on through its calls, then parts.
func calleesOf(opts *Options, file string, calls []parser.CallSite, refs []parser.ComponentRef, parts []Part) []callee {
	var out []callee

	called := make(map[string]bool)

	for i := range calls {
		call := &calls[i]

		if call.Component == "" && call.Variable == "" {
			continue
		}

		found, isDependency := followCall(opts, call, file, refs)
		if !isDependency {
			continue
		}

		found.where = lineLabel(call.Line)
		called[found.file] = true

		out = append(out, found)
	}

	for i := range parts {
		p := &parts[i]
		if p.File == file || p.IfNew && p.File != "" && called[p.File] {
			continue
		}

		out = append(out, callee{label: p.Label, file: p.File, where: p.Where})
	}

	return out
}

func lineLabel(line uint32) string { return "line " + strconv.FormatUint(uint64(line)+1, 10) }

// followCall finds what a call made in file depends on, and reports false for
// one that is no dependency, a method of a built-in value.
func followCall(opts *Options, call *parser.CallSite, file string, refs []parser.ComponentRef) (callee, bool) {
	if opts.Target != nil {
		target := opts.Target(fileuri.To(file), call)

		switch {
		case target.Kind.Definite():
			found := fileuri.Path(target.URI)

			return callee{label: filepath.Base(found) + "::" + target.FuncName, file: found, function: target.FuncName}, true
		case target.Kind == resolve.TargetBuiltin, target.Kind == resolve.TargetMember:
			return callee{}, false
		}

		// The receiver is what another call returned, not the ref it began with.
		if n := len(call.Chain); n > 0 {
			hop := parser.CallHopName(call.Chain[n-1])
			if strings.HasPrefix(hop, "$") {
				return callee{label: call.FuncName}, true
			}

			return callee{label: hop + "()." + call.FuncName}, true
		}
	}

	component := call.Component
	if component == "" {
		component = componentForReceiver(call.Variable, refs)
	}

	// $any and its like are clif's own, not a component's name.
	if strings.HasPrefix(component, "$") {
		component = ""
	}

	switch {
	case component != "":
		if found := opts.Resolver.ComponentPath(component, filepath.Dir(file)); found != "" {
			return callee{label: filepath.Base(found) + "::" + call.FuncName, file: found, function: call.FuncName}, true
		}

		return callee{label: component + "." + call.FuncName}, true
	case call.Variable != "":
		return callee{label: call.Variable + "." + call.FuncName}, true
	default: // on what another call returned
		return callee{label: call.FuncName}, true
	}
}

// componentForReceiver resolves a call's receiver to a component using the refs
// of the file the call lives in.
//
// The two are recorded under different keys on purpose: a receiver written
// `VARIABLES.svc` is stored on the call as "VARIABLES.svc", while the ref that
// identifies it is stored as "svc". Refs are keyed by bare name and it is the
// caller's job to strip the scope, which is what resolve.CanResolveCall does
// through the same helper. Reading call.Component directly — as this traversal
// did — sees an empty string for every scope-qualified receiver, which is how
// most CFML is written, so every edge came out dashed and the walk stopped at
// depth 0.
func componentForReceiver(variable string, refs []parser.ComponentRef) string {
	lookup := parser.StripReceiverScope(variable)
	if lookup == "" {
		return ""
	}

	for i := range refs {
		if strings.EqualFold(refs[i].Variable, lookup) {
			return refs[i].Component
		}
	}

	return ""
}

func derefRefs(ptrs []*parser.ComponentRef) []parser.ComponentRef {
	out := make([]parser.ComponentRef, 0, len(ptrs))
	for _, p := range ptrs {
		out = append(out, *p)
	}

	return out
}

// buildFromRefs traces component-level dependencies using ComponentRef data.
func buildFromRefs(opts *Options, startLabel, baseDir string, maxDepth int, seen map[string]bool) []graph.Edge {
	// baseDir travels with each node, for the reason given in buildFromCalls.
	type node struct {
		label   string
		file    string
		refs    []parser.ComponentRef
		baseDir string
	}

	var edges []graph.Edge

	queue := []node{{label: startLabel, file: fileuri.From(opts.DocURI), refs: opts.Refs, baseDir: baseDir}}

	for depth := 0; depth < maxDepth && len(queue) > 0; depth++ {
		var next []node

		for _, current := range queue {
			for i := range current.refs {
				ref := &current.refs[i]

				if ref.Component == "" || strings.HasPrefix(ref.Component, "$") {
					continue
				}

				resolved := opts.Resolver.ComponentPath(ref.Component, current.baseDir)
				toLabel := ref.Component

				if resolved != "" {
					toLabel = filepath.Base(resolved)
				}

				// Same node-identity requirement as in buildFromCalls.
				target := fmt.Sprintf("%s (line %d)", toLabel, ref.Line+1)

				edges = append(edges, graph.Edge{
					From:     current.label,
					To:       target,
					Dashed:   resolved == "",
					FromFile: current.file,
					ToFile:   resolved,
				})

				if resolved == "" {
					continue
				}

				targetKey := depSeenKey(resolved, "")
				if seen[targetKey] {
					continue
				}

				seen[targetKey] = true

				if opts.Index == nil {
					continue
				}

				next = append(next, node{
					label:   target,
					file:    resolved,
					refs:    derefRefs(opts.Index.RefsForFile(fileuri.To(resolved))),
					baseDir: filepath.Dir(resolved),
				})
			}
		}

		queue = next
	}

	return edges
}

// getFuncCalls returns the calls funcName makes inside the target file, and the
// refs that resolve their receivers, by asking the caller. Without a LoadCalls
// hook it returns nothing and the traversal stops after one hop — which is what
// it always did, because the Index it used to consult holds definitions and
// refs but no call sites.
//
// File-level tracing through buildFromRefs never had the limitation: refs *are*
// in the index, so it walks as far as MaxDepth on its own.
func getFuncCalls(opts *Options, fileURI uri.URI, funcName string) ([]parser.CallSite, []parser.ComponentRef) {
	if opts.LoadCalls == nil {
		return nil, nil
	}

	return opts.LoadCalls(fileURI, funcName)
}
