package route

import (
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

// Layout is a place that names a layout of ColdBox's or FW/1's, event.setLayout(
// "admin" ), and the file it is.
type Layout struct {
	Path       string
	Start, End int // of the name, without its extension
}

// layoutArgs are the functions given a layout, by the argument's name, and
// whether it is the first.
var layoutArgs = []struct {
	function, arg string
	first         bool
}{
	{"setLayout", "name", true},
	{"setView", "layout", false},
	{"renderLayout", "layout", true},
	{"layout", "layout", true},
	{"view", "layout", false},
}

// maxLayoutCall is the longest call an argument is looked for in.
const maxLayoutCall = 16 << 10

// Layouts is every layout content, the text of file, names that there is.
func (r *Resolver) Layouts(file, content string) []Layout {
	if !r.Config.PerApplication || r.Config.ControllerActions || lex.IndexFold(content, "layout") < 0 {
		return nil
	}

	var out []Layout

	layoutStrings(content, func(start, end int, module string, _ bool) {
		if l, ok := r.layout(file, content, start, end, module); ok {
			out = append(out, l)
		}
	})

	return out
}

// LayoutNames is what the string literal around offset at in content, the text
// of file, can name as a layout, each with its file, or nil where it names
// none.
func (r *Resolver) LayoutNames(file, content string, at int) map[string]string {
	if !r.Config.PerApplication || r.Config.ControllerActions {
		return nil
	}

	var out map[string]string

	layoutStrings(content, func(start, end int, module string, setting bool) {
		if out != nil || at <= start || at >= end || end-start < 2 || content[start] != '"' && content[start] != '\'' {
			return
		}

		out = map[string]string{}

		for _, dir := range r.layoutDirs(file, module) {
			_ = filepath.WalkDir(filepath.Join(dir, "layouts"), func(p string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() || !strings.EqualFold(filepath.Ext(p), ".cfm") || len(out) >= maxLayouts {
					return nil //nolint:nilerr // a folder that cannot be read has none
				}

				name, err := filepath.Rel(filepath.Join(dir, "layouts"), p)
				if err != nil {
					return nil //nolint:nilerr // as above
				}

				name = filepath.ToSlash(name)
				if !setting {
					name = name[:len(name)-len(".cfm")]
				}

				if _, nearer := out[name]; !nearer {
					out[name] = p
				}

				return nil
			})
		}
	})

	return out
}

// maxLayouts is the most layouts that are offered.
const maxLayouts = 500

// layoutDirs are the folders of the applications, or of module, that a layout
// named in file may be in.
func (r *Resolver) layoutDirs(file, module string) []string {
	if module == "" {
		dirs, root := r.applications(file)
		if root != "" && !slices.Contains(dirs, root) {
			dirs = append(dirs, root)
		}

		return dirs
	}

	if r.Lookups.ModuleDirs == nil {
		return nil
	}

	return r.Lookups.ModuleDirs(module, file)
}

// layoutStrings finds what content gives for a layout's name, with the literal
// name of its module, if it gives one, and whether it is a setting, which has
// the file's extension.
func layoutStrings(content string, add func(start, end int, module string, setting bool)) {
	for i := 0; i < len(content); {
		if next := parser.SkipOpaque(content, i); next > i {
			i = next

			continue
		}

		if !lex.IsWordStart(content[i]) {
			i++

			continue
		}

		start := i
		for i < len(content) && lex.IsWord(content[i]) {
			i++
		}

		word := content[start:i]
		next := lex.SkipSpace(content, i)

		if next >= len(content) {
			return
		}

		// layoutSettings = { defaultLayout : "Main.cfm" }, and the older setting.
		if strings.EqualFold(word, "defaultLayout") && (content[next] == '=' || content[next] == ':') {
			at := lex.SkipSpace(content, next+1)
			add(at, stringEnd(content, at), "", true)

			continue
		}

		if content[next] != '(' {
			continue
		}

		for _, f := range layoutArgs {
			if !strings.EqualFold(word, f.function) {
				continue
			}

			args, _ := argsOf(content, start, min(len(content), start+maxLayoutCall))
			module := ""

			for _, a := range args {
				if a.name == "module" {
					module = strings.Trim(content[a.start:a.end], `"'`)
				}
			}

			for k, a := range args {
				if strings.EqualFold(a.name, f.arg) || k == 0 && a.name == "" && f.first {
					add(a.start, a.end, module, false)
				}
			}
		}
	}
}

func stringEnd(content string, at int) int {
	if at >= len(content) || content[at] != '"' && content[at] != '\'' {
		return at
	}

	return parser.SkipOpaque(content, at)
}

// layout is the one the string literal content[start:end], quotes and all,
// names in file.
func (r *Resolver) layout(file, content string, start, end int, module string) (Layout, bool) {
	if end-start < 3 || content[start] != '"' && content[start] != '\'' || content[end-1] != content[start] || r.Lookups.FindFile == nil {
		return Layout{}, false
	}

	start, end = start+1, end-1
	if ext := filepath.Ext(content[start:end]); lex.HasPrefixFold(ext, ".cfm") {
		end -= len(ext)
	}

	name := content[start:end]
	if name == "" || strings.ContainsAny(name, "#\"' :\\") || strings.Contains(name, "..") {
		return Layout{}, false
	}

	dirs, root := r.applications(file)
	if module != "" {
		if r.Lookups.ModuleDirs == nil {
			return Layout{}, false
		}

		if dirs = r.Lookups.ModuleDirs(module, file); len(dirs) == 0 {
			return Layout{}, false
		}
	}

	rel := "layouts/" + strings.TrimPrefix(name, "/") + ".cfm"

	for _, dir := range dirs {
		in := root
		if module != "" {
			in = r.rootOf(dir)
		}

		if in == "" {
			continue
		}

		if path := r.in(dir, in).Lookups.FindFile(rel); path != "" {
			return Layout{Path: path, Start: start, End: end}, true
		}
	}

	if module == "" {
		if path := r.Lookups.FindFile(rel); path != "" {
			return Layout{Path: path, Start: start, End: end}, true
		}
	}

	return Layout{}, false
}
