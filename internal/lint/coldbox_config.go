package lint

import (
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// coldBoxConfigFiles are the components whose configure() ColdBox runs, before
// it reads their settings out of the component's variables scope.
var coldBoxConfigFiles = map[string]bool{
	"moduleconfig.cfc": true, "coldbox.cfc": true, "wirebox.cfc": true, "cachebox.cfc": true, "logbox.cfc": true,
}

// coldBoxConfigNames are the settings a ColdBox configuration component makes,
// lowercased: what its configure() sets, unscoped, to a struct or an array.
// `settings = {}` is how ColdBox documents them, and declared with var they
// would be lost. Any name can be one, since modules read their own from there.
// Another function (`development()`) then changes the same ones.
func coldBoxConfigNames(fc *FileContext) map[string]bool {
	if !coldBoxConfigFiles[strings.ToLower(fc.Path[strings.LastIndexAny(fc.Path, `/\`)+1:])] {
		return nil
	}

	names := map[string]bool{}

	for _, a := range fc.functionScopes() {
		if !strings.EqualFold(a.funcName, "configure") {
			continue
		}

		for _, w := range a.bareWrites {
			if !w.inside && setsCollection(fc.Text(), w.offset) {
				names[strings.ToLower(w.name)] = true
			}
		}
	}

	return names
}

// setsCollection reports whether the variable at offset is assigned a struct
// or an array there.
func setsCollection(src string, offset int) bool {
	if offset < 0 || offset >= len(src) {
		return false
	}

	sc := parser.NewScriptScanner(src[offset:])
	sc.NextSkipComments()

	if sc.NextSkipComments().Kind != parser.TokEquals {
		return false
	}

	switch tok := sc.NextSkipComments(); tok.Kind {
	case parser.TokLBrace, parser.TokLBracket:
		return true
	case parser.TokIdent:
		return strings.EqualFold(tok.Value, "structNew") || strings.EqualFold(tok.Value, "arrayNew")
	default:
		return false
	}
}
