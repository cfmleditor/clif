// Package refs provides shared logic for finding function/component references across files.
package refs

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/lex"
	cflog "github.com/cfmleditor/clif/internal/log"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/vfs"
)

// Entry represents a single reference found.
type Entry struct {
	File      string `json:"file"`
	Function  string `json:"function,omitempty"` // enclosing function containing the call/ref
	Variable  string `json:"variable,omitempty"`
	Call      string `json:"call,omitempty"`
	Component string `json:"component,omitempty"`
	Line      uint32 `json:"line"`
	Resolved  bool   `json:"resolved"`
	// Depth and Via describe how this entry relates to the originally traced
	// function: Depth 0 is a direct call to it. Depth N>0 means this call is
	// to Via (a same-named wrapper function found ViaFile away) which itself,
	// N-1 hops further on, reaches the traced function. Set by Trace; zero
	// value for entries returned directly from Find.
	Depth   int    `json:"depth"`
	Via     string `json:"via,omitempty"`
	ViaFile string `json:"viaFile,omitempty"`
	// Reason explains why an unresolved call couldn't be verified against the
	// traced target (e.g. "variable 'x' has no component ref"). Empty when
	// Resolved is true, or when Options.Reason wasn't supplied.
	Reason string `json:"reason,omitempty"`

	// Start is the byte offset in the file's text of the called name, and
	// HasStart whether it is known (a call the parser could not place has
	// none). Line alone cannot tell two calls of one name on a line apart; a
	// caller wanting the place of each reads it from here. Not part of the
	// JSON report, which keeps the shape it had.
	Start    int  `json:"-"`
	HasStart bool `json:"-"`

	// Shared is set on a call that is as well a call of another component's
	// function: its receiver is given either. Renaming it breaks the other.
	Shared bool `json:"-"`

	// ByName is set on a call that names the function in a string or an
	// attribute: <cfinvoke method="save">, invoke( o, "save" ), o[ "save" ]().
	ByName bool `json:"-"`
}

// Options configures what to search for.
type Options struct {
	FuncName  string // function name to find calls to (empty = skip)
	Component string // component dot-path to find refs to (empty = skip)
	// ComponentFile is the file Component names, so that it is found however a
	// file names it: from the root, beside itself or through a mapping. Without
	// it only the name as given is.
	ComponentFile string

	SourceFile string // absolute path of the source file (same-file calls always match)

	// AlsoSources are further files whose calls are references to the same
	// function: an interface and the components implementing it. A call
	// matches when its receiver resolves to SourceFile or to any of them.
	AlsoSources []string

	// Resolver is the workspace's. Every file is parsed as the workspace types
	// it (resolve.Resolver.ParseFile), a call's component is checked to define
	// the function, and, with a SourceFile, to be the one searched for. The
	// editor's find-references and `clif refs` each wired their own closures to
	// do this, and the command line wired none, so the two answered one
	// question differently.
	Resolver *resolve.Resolver

	// ResolverFor, when set, gives the resolver a file is read with, for a
	// search over several projects, each with settings of its own.
	ResolverFor func(file string) *resolve.Resolver

	// Explain gives a call that did not resolve the reason it did not, from the
	// same resolution `unresolved` runs.
	Explain bool

	// Done, once closed, stops the search: no further file is read, and what
	// was found so far is returned. The language server closes it when the
	// editor cancels the request. Nil never stops.
	Done <-chan struct{}
}

// forFile is the options file f is searched under: its own project's resolver
// in place of the workspace's.
func (o *Options) forFile(f string) *Options {
	if o.ResolverFor == nil {
		return o
	}

	own := *o
	if r := o.ResolverFor(f); r != nil {
		own.Resolver = r
	}

	return &own
}

// stopped reports whether done has been closed; a nil done never is.
func stopped(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}

// Find scans all CFML files under roots and returns matching references.
func Find(fsys vfs.FS, roots []string, opts *Options) []Entry {
	entries, _ := FindCounted(fsys, roots, opts)

	return entries
}

// FindCounted is [Find] plus the size of the file set it searched.
//
// The count is how many CFML files the walk of roots turned up, which is the
// scope of the search and so what a caller reporting "files scanned" means. It
// is deliberately not the number of files parsed: findInFiles skips parsing any
// file whose text cannot contain the target at all, and reporting that smaller
// number would describe an implementation detail instead of the search.
func FindCounted(fsys vfs.FS, roots []string, opts *Options) ([]Entry, int) {
	files := cfpath.CollectCFML(fsys, roots)

	return findInFiles(fsys, files, opts), len(files)
}

// FindCalls is a convenience wrapper for finding function calls. It returns the
// entries and the number of files searched, as [FindCounted] defines it.
func FindCalls(fsys vfs.FS, roots []string, funcName string, r *resolve.Resolver) ([]Entry, int) {
	return FindCounted(fsys, roots, &Options{FuncName: funcName, Resolver: r})
}

// FindComponentRefs is a convenience wrapper for finding component references.
// It returns the entries and the number of files searched, as [FindCounted]
// defines it.
func FindComponentRefs(fsys vfs.FS, roots []string, component string, r *resolve.Resolver) ([]Entry, int) {
	return findComponent(fsys, roots, component, &Options{Resolver: r})
}

// inRoot is the file component names from root, a file or directory searched.
func (o *Options) inRoot(component, root string) string {
	if cfpath.IsCFMLFile(root) {
		root = filepath.Dir(root)
	}

	return o.forFile(filepath.Join(root, "x.cfm")).Resolver.ComponentPath(component, root)
}

// findComponent is FindComponentRefs with the resolvers opts holds.
func findComponent(fsys vfs.FS, roots []string, component string, opts *Options) ([]Entry, int) {
	opts.Component = component

	for _, root := range roots {
		if opts.ComponentFile = opts.inRoot(component, root); opts.ComponentFile != "" {
			break
		}
	}

	return FindCounted(fsys, roots, opts)
}

// FindTarget finds the references to what target names: a component's dot-path, or a
// function. A name with no dot that is no function's in the workspace, and is
// one component's, is that component.
//
// resolverFor, unless nil, gives each file's own resolver ([Options.ResolverFor]).
func FindTarget(fsys vfs.FS, roots []string, target string, r *resolve.Resolver, resolverFor func(file string) *resolve.Resolver) ([]Entry, int) {
	opts := Options{Resolver: r, ResolverFor: resolverFor}

	if strings.Contains(target, ".") {
		return findComponent(fsys, roots, target, &opts)
	}

	if len(r.Index.Lookup(target)) == 0 {
		for _, root := range roots {
			if opts.inRoot(target, root) != "" {
				return findComponent(fsys, roots, target, &opts)
			}
		}

		if files := ComponentsNamed(r, target); len(files) == 1 {
			opts.Component, opts.ComponentFile = target, files[0]

			return FindCounted(fsys, roots, &opts)
		}
	}

	opts.FuncName = target

	return FindCounted(fsys, roots, &opts)
}

// ComponentsNamed is the indexed components whose file is called name, in path
// order.
func ComponentsNamed(r *resolve.Resolver, name string) []string {
	var files []string

	for _, u := range r.Index.ComponentFiles() {
		file := cfpath.FromURI(string(u))
		if strings.EqualFold(strings.TrimSuffix(filepath.Base(file), filepath.Ext(file)), name) {
			files = append(files, file)
		}
	}

	slices.Sort(files)

	return files
}

// FindCallsMany scans all CFML files under roots once and returns matched call
// entries grouped by lowercased function name for every function in funcNames
// declared in sourceFile. When sourceFile is non-empty and not yet on disk
// (such as an unsaved editor buffer served through fsys), it is still included.
//
// also names, by lowercased function name, the further files whose calls count
// as references to that function ([Options.AlsoSources]); nil for none. done
// stops the search as [Options.Done] does. skip is asked once for each file,
// in turn, and leaves out those it reports; nil for none.
func FindCallsMany(done <-chan struct{}, fsys vfs.FS, roots []string, funcNames []string, sourceFile string, also map[string][]string, skip func(file string) bool, r *resolve.Resolver) map[string][]Entry {
	if len(funcNames) == 0 {
		return nil
	}

	targets := make([]string, 0, len(funcNames))
	seen := make(map[string]struct{}, len(funcNames))

	for _, name := range funcNames {
		lower := strings.ToLower(name)
		if lower == "" {
			continue
		}

		if _, dup := seen[lower]; dup {
			continue
		}

		seen[lower] = struct{}{}

		targets = append(targets, lower)
	}

	if len(targets) == 0 {
		return nil
	}

	files := cfpath.CollectCFML(fsys, roots)
	if sourceFile != "" && !slices.ContainsFunc(files, func(f string) bool { return cfpath.SamePath(f, sourceFile) }) {
		files = append(files, sourceFile)
	}

	if skip != nil {
		files = slices.DeleteFunc(files, skip)
	}

	results := make(map[string][]Entry, len(targets))

	for _, perFile := range eachFile(done, files, func(f string) map[string][]Entry {
		return findManyInFileRecovered(fsys, f, targets, sourceFile, also, r)
	}) {
		for k, entries := range perFile {
			results[k] = append(results[k], entries...)
		}
	}

	return results
}

func findManyInFileRecovered(fsys vfs.FS, f string, targets []string, sourceFile string, also map[string][]string, r *resolve.Resolver) (entries map[string][]Entry) {
	defer func() {
		if rec := recover(); rec != nil {
			cflog.Recovered(nil, "reference search panic", rec, cflog.String("file", f))

			entries = nil
		}
	}()

	return findManyInFile(fsys, f, targets, sourceFile, also, r)
}

func findManyInFile(fsys vfs.FS, f string, targets []string, sourceFile string, also map[string][]string, r *resolve.Resolver) map[string][]Entry {
	content, err := vfs.ReadString(fsys, f)
	if err != nil {
		return nil
	}

	content, isText := cfpath.AsTextString(content)
	if !isText {
		return nil
	}

	matched, other := usedNames(content, targets)

	if len(matched) == 0 {
		return nil
	}

	m := newMatcher(r, f, content, matched, other)
	if len(m.calls) == 0 {
		return nil
	}

	out := make(map[string][]Entry)

	for j := range m.calls {
		call := &m.calls[j]
		key := strings.ToLower(call.FuncName)

		// Per function: the related files are those of the name called.
		opts := &Options{SourceFile: sourceFile, AlsoSources: also[key], Resolver: r}

		if resolved, ok := m.match(call, opts); ok {
			out[key] = append(out[key], m.entry(call, resolved, opts))
		}
	}

	return out
}

// usedNames are those of names (lowercased) that content may use, and whether
// it may use one without calling it.
func usedNames(content string, names []string) (used []string, other bool) {
	for _, name := range names {
		called, otherwise := mayUse(content, name)
		if called || otherwise {
			used = append(used, name)
		}

		other = other || otherwise
	}

	return used, other
}

func findInFiles(fsys vfs.FS, files []string, opts *Options) []Entry {
	return slices.Concat(eachFile(opts.Done, files, func(f string) []Entry { return findInFileRecovered(fsys, f, opts) })...)
}

// eachFile is find's answer for each of files, in their order whatever order
// the workers finished in: the same search gives the same list every run, and
// a trace, which follows a limited number of functions, follows the same ones.
// It starts no more files once done is closed. find must not panic: a worker
// is outside the caller's recovery.
func eachFile[T any](done <-chan struct{}, files []string, find func(file string) T) []T {
	results := make([]T, len(files))
	sem := make(chan struct{}, 8)

	var wg sync.WaitGroup

	for i, f := range files {
		if stopped(done) {
			break
		}

		sem <- struct{}{}

		wg.Go(func() {
			defer func() { <-sem }()

			results[i] = find(f)
		})
	}

	wg.Wait()

	return results
}

// findInFileRecovered is findInFile, with a panic on the file recorded and
// the file read as holding no references. It runs on a worker goroutine,
// which the caller's recovery does not cover: textDocument/references and
// clif.findRefs search inside the language server, and one bad file ended it.
func findInFileRecovered(fsys vfs.FS, f string, opts *Options) (entries []Entry) {
	defer func() {
		if rec := recover(); rec != nil {
			cflog.Recovered(nil, "reference search panic", rec, cflog.String("file", f))

			entries = nil
		}
	}()

	return findInFile(fsys, f, opts.forFile(f))
}

// findInFile is findInFiles for one file.
func findInFile(fsys vfs.FS, f string, opts *Options) []Entry {
	funcTarget := strings.ToLower(opts.FuncName)

	content, err := vfs.ReadString(fsys, f)
	if err != nil {
		return nil
	}

	content, isText := cfpath.AsTextString(content)
	if !isText {
		return nil
	}

	// Quick check: skip files that don't contain the function name
	if funcTarget != "" && lex.IndexFold(content, funcTarget) < 0 {
		return nil
	}

	// The refs are those the configured resolvers name: a reference is to the
	// component the resolver names, not to the `any` the called function
	// declares it returns.
	var entries []Entry

	if opts.Component != "" {
		entries = componentEntries(f, content, opts)
	}

	if funcTarget == "" {
		return entries
	}

	matched, other := usedNames(content, []string{funcTarget})
	if len(matched) == 0 {
		return entries
	}

	// Function call matching (from parsed call sites — includes all scopes)
	m := newMatcher(opts.Resolver, f, content, []string{opts.FuncName}, other)

	for j := range m.calls {
		call := &m.calls[j]

		if resolved, ok := m.match(call, opts); ok {
			e := m.entry(call, resolved, opts)
			e.Shared = m.shared(call, opts)
			entries = append(entries, e)
		}
	}

	return entries
}

// componentEntries is findInFile for a component: each place the text names
// it, and each variable a configured resolver gives it on a line that does not.
func componentEntries(f, content string, opts *Options) []Entry {
	dir := filepath.Dir(f)
	is := make(map[string]bool)

	names := func(component string) bool {
		found, ok := is[component]
		if !ok {
			found = strings.EqualFold(component, opts.Component)
			if !found && opts.ComponentFile != "" {
				file := opts.Resolver.ComponentPath(component, dir)
				found = file != "" && cfpath.SamePath(file, opts.ComponentFile)
			}

			is[component] = found
		}

		return found
	}

	pr := opts.Resolver.ParseFile(f, content, resolve.ParseSpec{AllScopes: true, ByResolversOnly: true})
	variables := make(map[uint32]string)

	add := func(refs []parser.ComponentRef) {
		for i := range refs {
			if names(refs[i].Component) {
				variables[refs[i].Line] = refs[i].Variable
			}
		}
	}

	add(pr.ComponentRefs)

	for i := range pr.Scopes {
		local, _ := pr.FuncRefs(pr.Scopes[i].Start, pr.Scopes[i].End)
		add(local)
	}

	var entries []Entry

	lines := parser.NewLineTable(content)
	named := make(map[uint32]bool)

	for _, n := range parser.ComponentNames(content) {
		if !names(n.Name) {
			continue
		}

		line := conv.Uint32(lines.LineOf(n.Start))
		named[line] = true

		entries = append(entries, Entry{
			File: f, Function: pr.FuncScopeAt(int(line)).Name, Variable: variables[line], Component: n.Name, Line: line, Resolved: true,
			Start: n.Start + strings.LastIndexByte(n.Name, '.') + 1, HasStart: true,
		})
	}

	for line, variable := range variables {
		if !named[line] {
			entries = append(entries, Entry{
				File: f, Function: pr.FuncScopeAt(int(line)).Name, Variable: variable, Line: line, Resolved: true,
			})
		}
	}

	slices.SortStableFunc(entries, func(a, b Entry) int { return cmp.Compare(a.Line, b.Line) })

	return entries
}

// isSource reports whether path is the file searched for or one of the files
// that count as it (Options.AlsoSources).
func (o *Options) isSource(path string) bool {
	if cfpath.SamePath(path, o.SourceFile) {
		return true
	}

	return slices.ContainsFunc(o.AlsoSources, func(s string) bool { return cfpath.SamePath(path, s) })
}

// componentCalls reports whether a call to funcName on component is a call to
// the function being searched for: the component has it, declared or inherited
// through its extends chain, and is the file searched for or one that counts as
// it (Options.AlsoSources). Inheriting counts: a component that does not
// redeclare the function still answers the call, and whether that call is a
// reference to the function searched for is the file test's to decide. A
// component may be several alternatives, "A|B", when what a receiver holds
// depends on the subclass; any one matching is enough.
func (o *Options) componentCalls(component, funcName, dir string) bool {
	for alt := range strings.SplitSeq(component, "|") {
		if !o.Resolver.HasFunction(alt, funcName, dir) && o.Resolver.ResolveFunc(alt, funcName, dir) == nil {
			continue
		}

		if o.SourceFile == "" || o.isSource(o.Resolver.ComponentPath(alt, dir)) {
			return true
		}
	}

	return false
}

// entry is callEntry for a call of m's file.
func (m *matcher) entry(call *parser.CallSite, resolved bool, opts *Options) Entry {
	e := callEntry(call, m.pr, m.file, resolved, opts)
	e.ByName = m.kind(call) == useByName

	return e
}

// callEntry is the report entry for a matched call.
func callEntry(call *parser.CallSite, pr *parser.ParseResult, f string, resolved bool, opts *Options) Entry {
	callText := call.Text
	if callText == "" {
		if line, ok := pr.LineText(int(call.Line)); ok {
			callText = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		}
	}

	reason := ""
	if !resolved && opts.Explain {
		reason = opts.Resolver.CanResolveCall(call, pr, filepath.Dir(f))
		if reason != "" {
			// Restate the call target so the reason reads standalone —
			// readers scanning one line at a time (without the group
			// header above it) can otherwise lose track of which
			// function/hop this failure was checked against.
			target := call.FuncName
			if call.Variable != "" {
				target = call.Variable + "." + call.FuncName
			}

			reason = fmt.Sprintf("%s (needed for %s())", reason, target)
		}
	}

	return Entry{
		File: f, Function: call.Caller, Call: callText,
		Component: call.Component, Variable: call.Variable,
		Line: call.Line, Resolved: resolved, Reason: reason,
		Start: int(call.StartByte), HasStart: call.HasSpan,
	}
}
