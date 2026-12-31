package server

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"hash/maphash"
	"maps"
	"slices"
	"strings"
	"time"

	cflog "github.com/cfmleditor/clif/internal/log"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/refs"
	"github.com/cfmleditor/clif/internal/resolve"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

func (s *Server) codeLensProvider() *protocol.CodeLensOptions {
	if !s.References {
		return nil
	}

	return &protocol.CodeLensOptions{}
}

// handleCodeLens answers textDocument/codeLens with usage counts above each
// function declaration in the document that has known calls. All functions in
// the document share one workspace reference pass via refs.FindCallsMany.
func (s *Server) handleCodeLens(ctx context.Context, rawParams []byte) (any, error) {
	if !s.References {
		return nil, nil
	}

	var params protocol.CodeLensParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, err
	}

	docURI := params.TextDocument.URI
	start := time.Now()

	unlock := s.lockDoc(docURI)

	s.mu.RLock()
	pr := s.parseResults[docURI]
	s.mu.RUnlock()

	if pr == nil {
		content, ok := s.getDocument(docURI)
		if !ok {
			unlock()

			return nil, nil
		}

		pr = parser.ParseWithOptions(docURI, content, &parser.ParseOptions{Shallow: true})
	}

	funcs := make([]parser.FunctionDef, 0, len(pr.Funcs))
	names := make([]string, 0, len(pr.Funcs))

	for i := range pr.Funcs {
		d := &pr.Funcs[i]
		if d.Generated || d.Name == "" {
			continue
		}

		funcs = append(funcs, *d)
		names = append(names, d.Name)
	}

	// Release the per-document lock before the workspace-wide call scan so
	// edits and requests on docURI are not blocked behind disk I/O.
	unlock()

	if len(funcs) == 0 {
		return []protocol.CodeLens{}, nil
	}

	sourceFile := cfpath.FromURI(string(docURI))
	related := s.relatedSourcesFor(sourceFile)
	also := make(map[string][]string, len(names))

	for _, name := range names {
		also[strings.ToLower(name)] = related(name)
	}

	// The functions were copied out under the lock; an editor typing in the
	// document cancels this lens request for the next, and now can.
	releaseReadLoop(ctx)

	counts := s.usageCounts(ctx, docURI, names, sourceFile, also)

	lenses := make([]protocol.CodeLens, 0, len(funcs))

	for i := range funcs {
		d := &funcs[i]
		count := counts[strings.ToLower(d.Name)]

		if count == 0 {
			continue
		}

		lenses = append(lenses, protocol.CodeLens{
			Range: funcDefRange(d),
			Command: protocol.Command{
				Title:   usageLensTitle(count),
				Command: "clif.findRefs",
				Arguments: []protocol.LSPAny{
					mustMarshal(d.Name),
					mustMarshal(string(docURI)),
				},
			},
		})
	}

	s.log.Debug("codeLens", cflog.Int("funcs", len(funcs)), cflog.Int("lenses", len(lenses)), cflog.Any("dur", time.Since(start)))

	return lenses, nil
}

// usageKey is what the usage counts of a document's functions depend on, the
// text of the files they are counted in apart.
type usageKey struct {
	resolver *resolve.Resolver
	paths    uint64 // moves when a file is saved or changes on disk
	restored uint64 // moves when a closed document's file is indexed again
	declared uint64 // what the open documents declare
	names    string
}

// usageCount is how many calls of a document's functions each file holds that
// was closed when it was read: by lowercased function name, nil for none.
type usageCount struct {
	key    usageKey
	byFile map[string]map[string]int
}

// usageCounts counts the calls of the functions named, by lowercased name.
//
// The editor asks again after every edit, and an edit inside a function changes
// what no other file calls: on MasaCMS each pause in typing searched the whole
// project, two seconds on every core. The counts of the closed files are kept
// while nothing they depend on moves, and only the open ones are read again.
// The index's generation is no such sign: it moves each time the document is
// indexed, soon after every edit. What a function returns only by way of code
// the index does not describe is seen when its file is saved.
func (s *Server) usageCounts(ctx context.Context, docURI uri.URI, names []string, sourceFile string, also map[string][]string) map[string]int {
	r := s.getResolver()

	s.mu.RLock()
	kept := s.usageCache[docURI]
	documents := slices.Sorted(maps.Keys(s.documents))
	s.mu.RUnlock()

	open := make(map[string]bool, len(documents))
	for _, u := range documents {
		open[cfpath.FromURI(string(u))] = true
	}

	// Read before the search: what moves during it is searched for again.
	key := usageKey{
		resolver: r, paths: r.PathEpoch(), restored: s.restoredFiles.Load(), declared: s.declaredBy(documents),
		names: strings.ToLower(strings.Join(names, "\n")),
	}

	if kept.key != key {
		kept = usageCount{key: key}
	}

	byFile := make(map[string]map[string]int, len(kept.byFile))
	skip := func(file string) bool {
		counts, known := kept.byFile[file]
		if open[file] {
			return false
		}

		byFile[file] = counts

		return known
	}

	found := refs.FindCallsMany(ctx.Done(), s.refsFS(), s.searchRootsFor(sourceFile), names, sourceFile, also, skip, r)
	totals := make(map[string]int, len(names))

	for file, counts := range byFile {
		if _, known := kept.byFile[file]; known {
			for name, n := range counts {
				totals[name] += n
			}
		}
	}

	for name, entries := range found {
		totals[name] += len(entries)

		for i := range entries {
			file := entries[i].File
			if open[file] {
				continue
			}

			if byFile[file] == nil {
				byFile[file] = map[string]int{}
			}

			byFile[file][name]++
		}
	}

	known := func(file string) bool {
		_, known := kept.byFile[file]

		return known && !open[file]
	}

	for file, counts := range s.routeCounts(names, sourceFile, also, known, ctx.Done()) {
		for name, n := range counts {
			totals[name] += n

			if open[file] {
				continue
			}

			if byFile[file] == nil {
				byFile[file] = map[string]int{}
			}

			byFile[file][name] += n
		}
	}

	// A cancelled search has read only some of the files.
	if ctx.Err() != nil {
		return totals
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, still := s.documents[docURI]; still {
		if s.usageCache == nil {
			s.usageCache = map[uri.URI]usageCount{}
		}

		s.usageCache[docURI] = usageCount{key: key, byFile: byFile}
	}

	return totals
}

var declaredSeed = maphash.MakeSeed()

// declaredBy is a hash of what the index holds of the documents that a call in
// another file can see, and not where in them it is.
func (s *Server) declaredBy(documents []uri.URI) uint64 {
	var h maphash.Hash

	h.SetSeed(declaredSeed)

	for _, u := range documents {
		extends, _ := s.index.ExtendsForFile(u)
		_, _ = fmt.Fprintf(&h, "%q %q %q %q %q\n", u, extends, s.index.ImplementsForFile(u), s.index.IncludesForFile(u), s.index.ThisVarsForFile(u))

		for _, f := range s.index.FunctionsForFile(u) {
			_, _ = fmt.Fprintf(&h, "%q %t %t %q %q %q %q %t %+v %+v", f.Name, f.Private, f.Generated,
				f.ReturnType, f.ReturnComponent, f.ElementComponent, f.DocReturn, f.ReturnsUntyped, f.ReturnSources, f.CollectionValues)

			if f.ReturnVia != nil {
				_, _ = fmt.Fprintf(&h, " %+v", *f.ReturnVia)
			}

			for i := range f.Arguments {
				a := &f.Arguments[i]
				_, _ = fmt.Fprintf(&h, " %q %q %q %q", a.Name, a.Type, a.Hint, a.Component)
			}

			_ = h.WriteByte('\n')
		}

		for _, ref := range s.index.RefsForFile(u) {
			_, _ = fmt.Fprintf(&h, "%q %q %t\n", ref.Variable, ref.Component, ref.This)
		}
	}

	return h.Sum64()
}

// handleCodeLensResolve answers codeLens/resolve. Lenses are already populated
// in one shared pass during textDocument/codeLens, so resolve returns the lens
// unchanged.
func (s *Server) handleCodeLensResolve(_ context.Context, rawParams []byte) (any, error) {
	var lens protocol.CodeLens
	if err := json.Unmarshal(rawParams, &lens); err != nil {
		return nil, err
	}

	return lens, nil
}

func usageLensTitle(count int) string {
	if count == 1 {
		return "1 usage"
	}

	return fmt.Sprintf("%d usages", count)
}
