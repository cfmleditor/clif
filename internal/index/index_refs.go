package index

import (
	"maps"
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/uri"
)

// LookupComponentRef returns component references for the given variable name.
func (idx *Index) LookupComponentRef(variable string) []*parser.ComponentRef {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	return snapshot(idx.comprefs[strings.ToLower(variable)])
}

// RefsForFile returns all component references indexed for a specific file.
func (idx *Index) RefsForFile(fileURI uri.URI) []*parser.ComponentRef {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	return snapshot(idx.fileRefs[uriKey(fileURI)])
}

// ThisVarsForFile returns the this-scoped variable names for a file.
func (idx *Index) ThisVarsForFile(fileURI uri.URI) []string {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	return snapshot(idx.thisVars[uriKey(fileURI)])
}

// SetThisVars stores this-scoped variable names for a file. Indexing a parse
// writes them with the rest of the file (IndexParsedFile), and a fact a reader
// can ask for belongs there: written in a call of its own after the file is
// indexed, it lets a reader in between find the file without it.
func (idx *Index) SetThisVars(fileURI uri.URI, vars []string) {
	// Owned, for the reason ownFunc gives: the caller's slice is a live
	// ParseResult's, and the index must be the only writer of what it stores.
	// The strings are copied as well as the slice: they are substrings of the
	// file's source, and copying only the slice left every component with a
	// this-scoped variable pinning its whole file — on the workspace scan, which
	// calls this for every file it indexes.
	owned := cloneStrings(vars)

	idx.mu.Lock()
	idx.thisVars[uriKey(fileURI)] = owned
	idx.mu.Unlock()
}

// cloneStrings copies a slice of strings and every string in it, so nothing
// the result holds shares memory with the source the strings were cut from.
// nil for an empty input, as snapshot answers.
func cloneStrings(ss []string) []string {
	if len(ss) == 0 {
		return nil
	}

	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = strings.Clone(s)
	}

	return out
}

// LookupComponentRefInFile returns the component ref for a variable in a specific file
// that is closest to (but not after) the given line.
//
// It searches the file's own refs for the name, not the name's bucket for the
// file. Both views hold the same entries, so the answer is the same, but the
// sizes are not: comprefs is keyed by variable name, and the names this is
// asked about are the ordinary ones — svc, dao, qry — so that bucket holds one
// entry per file in the workspace. Searching it meant a uriKey per entry, which
// lowercases and percent-decodes and so allocates, on a lookup that hover,
// definition and completion each perform on the keystroke (hover twice).
//
// Measured on a 5,000-file workspace: 0.98ms and 160KB per lookup, against
// 0.29µs and 32 bytes now, flat as the workspace grows. The trade is real but
// small and bounded by the open file: where the old form found the name's
// bucket holding one entry, a file declaring 200 refs now costs 1.6µs against
// the 0.34µs it used to.
func (idx *Index) LookupComponentRefInFile(variable string, fileURI uri.URI, line uint32) *parser.ComponentRef {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	var best *parser.ComponentRef

	for _, ref := range idx.fileRefs[uriKey(fileURI)] {
		if ref.Line > line || !strings.EqualFold(ref.Variable, variable) {
			continue
		}

		if ref.Component == "" || strings.HasPrefix(ref.Component, parser.NativeTypePrefix) {
			continue
		}

		if best == nil || ref.Line >= best.Line {
			best = ref
		}
	}

	return best
}

// SetBeans replaces the bean map with the given name→dot-path mapping.
func (idx *Index) SetBeans(beans map[string]string) {
	idx.mu.Lock()
	idx.beans = beans
	idx.mu.Unlock()
}

// Beans is the component of each bean, by its lowercased name.
func (idx *Index) Beans() map[string]string {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	return maps.Clone(idx.beans)
}

// LookupBean returns the component dot-path for a bean name (case-insensitive).
func (idx *Index) LookupBean(name string) string {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	return idx.beans[strings.ToLower(name)]
}
