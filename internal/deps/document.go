package deps

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/resolve"
	"go.lsp.dev/uri"
)

// Document is one file to draw the dependencies of.
//
// The command line (`clif deps`) and the editor (`clif.exportDeps`) each
// assembled this by hand — which calls to start from, where the refs fall back
// to, how the walk loads another file — and the two copies of the loader were
// identical down to a comment. They differ in one thing only, how a file is
// parsed, and that is the Parse callback.
type Document struct {
	// URI names the document; FuncName, when set, scopes the graph to one
	// function.
	URI      string
	FuncName string

	// PR is the document's own parse, with calls extracted. Nil when it could not
	// be read, in which case the graph falls back to IndexRefs.
	PR *parser.ParseResult

	// Parse parses any other file the walk reaches, privately. A nil result is a
	// file that could not be read.
	Parse func(fileURI uri.URI) *parser.ParseResult

	// IndexRefs are the component refs the index holds for the document, used
	// only when PR is nil.
	IndexRefs func() []parser.ComponentRef

	// Templates is the templates a parsed file runs (resolve.Resolver.TemplatesUsed).
	Templates func(pr *parser.ParseResult, file string) []resolve.TemplateUse

	Index    Index
	Resolver Resolver

	// Target follows a call of a parsed file (resolve.Resolver.ResolveCallTarget).
	Target func(call *parser.CallSite, pr *parser.ParseResult, baseDir string) (resolve.CallTarget, string)
}

// maxDocumentDepth bounds how far a document's graph follows its dependencies.
const maxDocumentDepth = 10

// BuildDocument generates the transitive dependency graph of a document.
func BuildDocument(d *Document) Result {
	var (
		calls []parser.CallSite
		refs  []parser.ComponentRef
	)

	if d.PR != nil {
		calls = DocumentCalls(d.PR, d.FuncName)
		refs = d.PR.ComponentRefs
	} else if d.IndexRefs != nil {
		refs = d.IndexRefs()
	}

	parse := memoised(d.Parse)

	var target func(uri.URI, *parser.CallSite) resolve.CallTarget

	if d.Target != nil {
		target = func(fileURI uri.URI, call *parser.CallSite) resolve.CallTarget {
			pr := d.PR
			if string(fileURI) != string(fileuri.To(fileuri.From(d.URI))) {
				pr = parse(fileURI)
			}

			if pr == nil {
				return resolve.CallTarget{}
			}

			found, _ := d.Target(call, pr, filepath.Dir(fileuri.Path(fileURI)))

			return found
		}
	}

	var parts []Part
	if d.PR != nil {
		parts = d.partsOf(d.PR, fileuri.From(d.URI), d.FuncName, d.FuncName == "")
	}

	return Build(&Options{
		Parts: parts,
		LoadParts: func(fileURI uri.URI, funcName string) []Part {
			pr := parse(fileURI)
			if pr == nil {
				return nil
			}

			return d.partsOf(pr, fileuri.Path(fileURI), funcName, false)
		},
		DocURI:    d.URI,
		FuncName:  d.FuncName,
		Calls:     calls,
		Refs:      refs,
		Index:     d.Index,
		Resolver:  d.Resolver,
		LoadCalls: CallLoader(parse),
		Target:    target,
		MaxDepth:  maxDocumentDepth,
	})
}

// partsOf is what pr, the parse of file, needs besides its calls: what one
// function does, or for no name the code outside every function, or with whole
// everything in the file. Only the document itself is taken whole: a component
// reached for one function, or as a base, does not need what its others do, and
// with it ColdBox's graph was four times the size.
func (d *Document) partsOf(pr *parser.ParseResult, file, funcName string, whole bool) []Part {
	var out []Part

	inScope := func(line uint32) bool {
		return whole || strings.EqualFold(pr.FuncScopeAt(int(line)).Name, funcName)
	}

	component := func(name, where string, ifNew bool) {
		if name == "" || strings.HasPrefix(name, "$") {
			return
		}

		p := Part{Label: name, Where: where, IfNew: ifNew}
		if found := d.Resolver.ComponentPath(name, filepath.Dir(file)); found != "" {
			p.File, p.Label = found, filepath.Base(found)
		}

		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}

	if funcName == "" {
		component(pr.Extends, "extends", false)
	}

	if d.Templates != nil {
		for _, use := range d.Templates(pr, file) {
			if inScope(use.Line) {
				out = append(out, Part{Label: filepath.Base(use.File), File: use.File, Where: lineLabel(use.Line)})
			}
		}
	}

	for i := range pr.Instantiations {
		if in := &pr.Instantiations[i]; inScope(in.Line) {
			component(in.Component, lineLabel(in.Line), true)
		}
	}

	for i := range pr.ComponentRefs {
		if ref := &pr.ComponentRefs[i]; inScope(ref.Line) && (whole || funcName == "") {
			component(ref.Component, lineLabel(ref.Line), true)
		}
	}

	return out
}

// callsOutsideFunctions is a page's own calls, and those of a component's body.
func callsOutsideFunctions(pr *parser.ParseResult) []parser.CallSite {
	var calls []parser.CallSite

	for i := range pr.Calls {
		if pr.Calls[i].Caller == "" {
			calls = append(calls, pr.Calls[i])
		}
	}

	return calls
}

// DocumentCalls are the calls a document's graph starts from: the calls of the
// function named, or, when none is, of every function and outside them all.
func DocumentCalls(pr *parser.ParseResult, funcName string) []parser.CallSite {
	var calls []parser.CallSite

	if funcName == "" {
		calls = callsOutsideFunctions(pr)
	}

	for _, sc := range pr.Scopes {
		if funcName == "" {
			calls = append(calls, pr.FuncCalls(sc.Start, sc.End)...)

			continue
		}

		if fn := functionAt(pr, funcName, sc.Start); fn != nil {
			return pr.FuncCalls(sc.Start, sc.End)
		}
	}

	return calls
}

// memoised parses each file once: one traversal asks about several functions in
// the same component and the parse is the expensive part. It is short-lived by
// design — one per graph, so it never becomes a second cache to invalidate.
func memoised(parse func(fileURI uri.URI) *parser.ParseResult) func(fileURI uri.URI) *parser.ParseResult {
	parsed := make(map[uri.URI]*parser.ParseResult)

	return func(fileURI uri.URI) *parser.ParseResult {
		pr, ok := parsed[fileURI]
		if !ok {
			pr = parse(fileURI)
			parsed[fileURI] = pr
		}

		return pr
	}
}

// CallLoader is the Options.LoadCalls hook over a parse: it parses a target file
// on demand so the traversal can continue past the first hop.
func CallLoader(parse func(fileURI uri.URI) *parser.ParseResult) func(fileURI uri.URI, funcName string) ([]parser.CallSite, []parser.ComponentRef) {
	return func(fileURI uri.URI, funcName string) ([]parser.CallSite, []parser.ComponentRef) {
		pr := parse(fileURI)
		if pr == nil {
			return nil, nil
		}

		if funcName == "" {
			return callsOutsideFunctions(pr), pr.ComponentRefs
		}

		for _, sc := range pr.Scopes {
			if functionAt(pr, funcName, sc.Start) == nil {
				continue
			}

			// This function's own locals first, then the file-level refs. A
			// `var svc = new Foo()` shadows a `variables.svc` of the same name,
			// and the consumer takes the first match — the other order made the
			// graph follow the shadowed component. resolve.CanResolveCall
			// resolves in this order too.
			return pr.FuncCalls(sc.Start, sc.End), slices.Concat(pr.FuncComponentRefs(sc.Start, sc.End), pr.ComponentRefs)
		}

		return nil, nil
	}
}

// functionAt is the function called name declared at line, or nil.
func functionAt(pr *parser.ParseResult, name string, line int) *parser.FunctionDef {
	for i := range pr.Funcs {
		f := &pr.Funcs[i]
		if strings.EqualFold(f.Name, name) && int(f.Line) == line {
			return f
		}
	}

	return nil
}
