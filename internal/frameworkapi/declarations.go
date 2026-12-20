package frameworkapi

import (
	"io/fs"
	"path/filepath"
	"strings"
	"sync"

	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
)

// StubDeclarations is what one stub declares: its dot-path and the lowercased
// name of every function it declares, a property's generated accessors
// included, once per declaration as the index counts them.
type StubDeclarations struct {
	Dotted string
	Funcs  []string
}

// declared is each framework's StubDeclarations, read from the embedded stubs
// the first time something asks for that framework.
var declared struct {
	sync.Mutex
	by map[string][]StubDeclarations
}

// Declarations lists what the stubs of the set's frameworks declare.
//
// The index holds a stub only once something in a run reached it, so asking
// the index how many components declare a name gave a full scan, which reaches
// more stubs, a different answer from `explain` or the editor. This reads every
// stub of the named frameworks, whatever a run reached.
func (s *Set) Declarations() []StubDeclarations {
	if s == nil {
		return nil
	}

	var out []StubDeclarations
	for _, fw := range s.frameworks {
		out = append(out, frameworkDeclarations(fw)...)
	}

	return out
}

func frameworkDeclarations(fw string) []StubDeclarations {
	declared.Lock()
	defer declared.Unlock()

	if out, ok := declared.by[fw]; ok {
		return out
	}

	var out []StubDeclarations

	_ = fs.WalkDir(stubs, "stubs/"+fw, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".cfc") {
			return err
		}

		data, err := stubs.ReadFile(p)
		if err != nil {
			return err
		}

		rel := strings.TrimPrefix(p, "stubs/"+fw+"/")
		file := filepath.Join(Root, fw, filepath.FromSlash(rel))
		pr := parser.ParseWithOptions(cfpath.ToURI(file), string(data), &parser.ParseOptions{Shallow: true})

		decl := StubDeclarations{Dotted: strings.ReplaceAll(strings.TrimSuffix(rel, ".cfc"), "/", ".")}
		for i := range pr.Funcs {
			decl.Funcs = append(decl.Funcs, strings.ToLower(pr.Funcs[i].Name))
		}

		out = append(out, decl)

		return nil
	})

	if declared.by == nil {
		declared.by = map[string][]StubDeclarations{}
	}

	declared.by[fw] = out

	return out
}
