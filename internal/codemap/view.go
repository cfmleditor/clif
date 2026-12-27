package codemap

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
)

// View is the part of a map someone asks to see: what `clif graph`'s options
// and the editor's clif.generateCodeMap say alike.
type View struct {
	Under    string   // keep what is under this path prefix
	Level    string   // call, file or package; anything else is every node
	From     []string // keep what these files and functions reach
	Live     bool     // keep what an entry point reaches
	Detached bool     // keep what no entry point reaches
	// UnderStrict cuts hard at Under (Filter, not FilterUnder).
	UnderStrict bool
}

// View is the part of m that v asks for. A path or a name that matches nothing
// is an error: an empty map reads as "nothing here".
func (m *Map) View(v *View) (*Map, error) {
	from := make([]string, 0, len(v.From))

	for _, name := range v.From {
		id, ok := m.nodeNamed(name)
		if !ok {
			return nil, fmt.Errorf("the map has no file or function %q; name one as path/to/File.cfc or path/to/File.cfc::function, from %s", name, m.Root)
		}

		from = append(from, id)
	}

	if v.Under != "" {
		if under := TypedPath(m.Root, v.Under); v.UnderStrict {
			m = m.Filter(under)
		} else {
			m = m.FilterUnder(under)
		}

		if len(m.Nodes) == 0 {
			return nil, fmt.Errorf("the map has nothing under %q; paths are from %s", v.Under, m.Root)
		}
	}

	switch {
	case len(from) > 0:
		m = m.Reachable(from)
	case v.Live:
		m = m.Reachable(nil)
	case v.Detached:
		m = m.Detached()
	}

	switch v.Level {
	case "call":
		m = m.CallGraph()
	case "file":
		m = m.Collapse(LevelFile)
	case "package":
		m = m.Collapse(LevelPackage)
	}

	return m, nil
}

// nodeNamed is the id of the node a person names: a file's path, and a function
// after "::", in any letter case.
func (m *Map) nodeNamed(name string) (string, bool) {
	file, fn, isFunc := strings.Cut(name, "::")

	id := TypedPath(m.Root, file)
	if isFunc {
		id += "::" + fn
	}

	folded := ""

	for i := range m.Nodes {
		switch {
		case m.Nodes[i].ID == id:
			return id, true
		case folded == "" && strings.EqualFold(m.Nodes[i].ID, id):
			folded = m.Nodes[i].ID
		}
	}

	return folded, folded != ""
}

// TypedPath is p, a path or glob a person typed, as the map writes paths: from
// its root, with forward slashes. An absolute path and `./src` are ones a shell
// completes, and each matched nothing, with no word that it had. A slash at the
// end stays, since a prefix with one is that folder alone.
func TypedPath(root, p string) string {
	out := filepath.ToSlash(p)
	slash := strings.HasSuffix(out, "/")

	if filepath.IsAbs(p) {
		if rel, err := filepath.Rel(root, p); err == nil {
			out = filepath.ToSlash(rel)
		}
	}

	out = path.Clean(out)

	switch {
	case out == ".":
		return ""
	case slash && !strings.HasSuffix(out, "/"):
		return out + "/"
	}

	return out
}

func typedPaths(root string, paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = TypedPath(root, p)
	}

	return out
}
