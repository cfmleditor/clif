package lint

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/resolve"
)

// maxSubclasses bounds the subclasses read for one component. A base with more
// is taken to have its methods used.
const maxSubclasses = 200

type extendersKey struct{}

// extenderNames is the files that write `extends=`, by the last name of what
// they extend, lowercased. It is a filter on the spelling, read without
// parsing: subclassFiles checks each file it takes from here.
type extenderNames struct {
	mu    sync.Mutex
	files map[string]map[string]bool // paths, noted once however often they are read
}

func extendersOf(res *resolve.Resolver) *extenderNames {
	names, _ := res.Attached(extendersKey{}, func() any { return &extenderNames{files: map[string]map[string]bool{}} }).(*extenderNames)

	return names
}

func (e *extenderNames) add(path, content string) {
	const attr = "extends"

	for pos := 0; pos < len(content); {
		off := parser.IndexFold(content[pos:], attr)
		if off < 0 {
			return
		}

		from := pos + off
		pos = from + len(attr)

		name := extendedName(content[from:min(len(content), from+300)])
		if name == "" {
			continue
		}

		name = strings.Clone(strings.ToLower(name)) // content is not kept for it

		e.mu.Lock()
		if e.files[name] == nil {
			e.files[name] = map[string]bool{}
		}

		e.files[name][path] = true
		e.mu.Unlock()
	}
}

func (e *extenderNames) named(name string) []string {
	e.mu.Lock()
	defer e.mu.Unlock()

	return slices.Sorted(maps.Keys(e.files[name]))
}

// extendedName is the last name of the value in text, which starts at
// `extends`: `extends="models.Base"` or `extends=models.Base`.
func extendedName(text string) string {
	sc := parser.NewSourceScanner(text)
	sc.NextSkipComments()

	if sc.NextSkipComments().Kind != parser.TokEquals {
		return ""
	}

	tok := sc.NextSkipComments()
	name := tok.Value

	if tok.Kind == parser.TokString {
		name = strings.TrimSpace(unquoteCFMLString(name))
	} else {
		for sc.PeekSkipComments().Kind == parser.TokDot {
			sc.NextSkipComments()

			name = sc.NextSkipComments().Value
		}
	}

	return name[strings.LastIndexAny(name, "./")+1:]
}

// privateRefsInSubclasses adds to used the targets named in the components that
// extend fc's, directly or not: CFML's private methods can be called, and
// overridden, by a subclass.
func privateRefsInSubclasses(fc *FileContext, targets, used map[string]bool) {
	if fc.Resolver == nil || fc.Resolver.FS == nil || fc.Resolver.Index == nil {
		return
	}

	noted := extendersOf(fc.Resolver)
	indexed := fc.Resolver.Index.ExtendersByName()

	extending := func(path string) []string {
		name := strings.ToLower(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
		files := noted.named(name)

		for _, e := range indexed[name] {
			files = append(files, cfpath.FromURI(e.URI))
		}

		return files
	}

	seen := map[string]bool{fileKey(fc.Path): true}
	read := 0

	for queue := []string{fc.Path}; len(queue) > 0; queue = queue[1:] {
		for _, sub := range extending(queue[0]) {
			if seen[fileKey(sub)] {
				continue
			}

			if allNamed(targets, used) {
				return
			}

			read++

			if read > maxSubclasses {
				for name := range targets {
					used[name] = true
				}

				return
			}

			if refsInSubclass(fc.Resolver, sub, queue[0], targets, used) {
				seen[fileKey(sub)] = true
				queue = append(queue, sub)
			}
		}
	}
}

func fileKey(path string) string { return strings.ToLower(filepath.Clean(path)) }

func allNamed(targets, used map[string]bool) bool {
	for name := range targets {
		if !used[name] {
			return false
		}
	}

	return true
}

// refsInSubclass adds to used the targets that the component at path names, and
// reports whether it extends base.
func refsInSubclass(res *resolve.Resolver, path, base string, targets, used map[string]bool) bool {
	content, err := res.FS.ReadFile(path)
	if err != nil {
		return false
	}

	fc := &FileContext{Path: path, Content: normalizeLineBreaks(content)}
	defer fc.Close()

	extends := contentFacts(res, "extends", path, content, func() string {
		return strings.Clone(strings.TrimSpace(fc.ParseResult().Extends))
	})
	if extends == "" {
		return false
	}

	parent := res.ComponentPath(extends, filepath.Dir(path))
	if parent == "" || !cfpath.SamePath(parent, base) {
		return false
	}

	for name := range collectPrivateMethodRefs(fc, targets, []privMethodHeader(nil)) {
		used[name] = true
	}

	privateRefsInIncludes(&FileContext{Path: path, Content: fc.Content, Resolver: res}, targets, used)

	return true
}
