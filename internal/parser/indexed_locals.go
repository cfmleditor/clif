package parser

import "strings"

type indexedLocal struct {
	source ReturnSource
	first  int
}

func (pr *ParseResult) hasIndexedLocalCall() bool {
	if !pr.extractCalls {
		return false
	}

	for _, calls := range pr.funcCallsMap {
		for i := range calls {
			if len(calls[i].Chain) > 0 && strings.HasSuffix(calls[i].Variable, "[]") {
				return true
			}
		}
	}

	return false
}

// Retain only one observed source per local struct. The settled graph
// already accounts for field aliases, element copies and unknown writes.
func (pr *ParseResult) recordIndexedLocals(writes []collectionWrite, ks *writeKeySet, nodes map[collKey]*collectionNode) {
	for i := range writes {
		w, k := &writes[i], ks.targets[i]
		if !w.element || !k.local() {
			continue
		}

		n := nodes[k]
		if n == nil || n.invalid || !n.structSeed || n.arraySeed || len(n.sources) != 1 {
			continue
		}

		if pr.indexedLocals == nil {
			pr.indexedLocals = make(map[string]indexedLocal)
		}

		key := ks.kt.text(k)
		if old, ok := pr.indexedLocals[key]; ok && old.first <= w.offset {
			continue
		}

		for _, source := range n.sources {
			pr.indexedLocals[key] = indexedLocal{source, w.offset}
		}
	}
}

// IndexedLocalSource supplies evidence for a chain on a local struct
// value. Aliases can escape, so this is unsuitable for strict lookup.
func (pr *ParseResult) IndexedLocalSource(site *CallSite) (ReturnSource, bool) {
	if pr.indexedLocals == nil || !site.HasSpan || len(site.Chain) == 0 {
		return ReturnSource{}, false
	}

	name, ok := strings.CutSuffix(strings.ToLower(site.Variable), "[]")
	if !ok {
		return ReturnSource{}, false
	}

	scope := pr.FuncScopeAt(int(site.Line))

	v, ok := pr.indexedLocals[funcKey(scope.Start, scope.End).String()+"\t"+strings.TrimPrefix(name, "local.")]
	if !ok || v.first >= int(site.StartByte) {
		return ReturnSource{}, false
	}

	return v.source, true
}
