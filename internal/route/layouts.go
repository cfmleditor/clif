package route

import (
	"path/filepath"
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

	add := func(start, end int, module string) {
		if l, ok := r.layout(file, content, start, end, module); ok {
			out = append(out, l)
		}
	}

	for i := 0; i < len(content); {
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
			break
		}

		// layoutSettings = { defaultLayout : "Main.cfm" }, and the older setting.
		if strings.EqualFold(word, "defaultLayout") && (content[next] == '=' || content[next] == ':') {
			at := lex.SkipSpace(content, next+1)
			add(at, stringEnd(content, at), "")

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
					add(a.start, a.end, module)
				}
			}
		}
	}

	return out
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
