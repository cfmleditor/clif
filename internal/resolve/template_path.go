package resolve

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"

	cfpath "github.com/cfmleditor/clif/internal/path"
)

// TemplatePath is the file a template path (`../header.cfm`, `/views/list.cfm`)
// names from a page in baseDir, or "". It depends only on the two, and a scan
// asks it for the same include once per lookup through it, which made it a
// quarter of the CPU of an unresolved scan: IncludePath memoises it beside
// resolveCache, and InvalidatePaths drops both.
//
// A path in the wrong case names the file on Windows and macOS, and so in a
// project written there, whatever clif runs on: with no exact match, the case
// is let go, as a component's dot-path always is.
func (r *Resolver) TemplatePath(raw, baseDir string) string {
	candidates := r.templateCandidates(raw, baseDir)
	for _, c := range candidates {
		if r.isFile(c) {
			return c
		}
	}

	for _, c := range candidates {
		if p := r.foldedPath(c); p != "" && r.isFile(p) {
			return p
		}
	}

	return ""
}

func (r *Resolver) isFile(path string) bool {
	info, err := r.fs().Stat(path)

	return err == nil && !info.IsDir()
}

// foldedPath is the path as the disk spells it, whatever case it is in, or "".
// Only what is below the deepest folder that exists is looked for.
func (r *Resolver) foldedPath(path string) string {
	for dir, rest := filepath.Dir(path), filepath.Base(path); ; dir, rest = filepath.Dir(dir), filepath.Base(dir)+"/"+rest {
		if info, err := r.fs().Stat(dir); err == nil && info.IsDir() {
			return cfpath.FindFold(dir, rest, r.dirs())
		}

		if dir == filepath.Dir(dir) {
			return ""
		}
	}
}

// templateCandidates is where the template or folder raw names from a page in
// baseDir may be, likeliest first. A path from the root (`/views/x.cfm`) is one
// through a mapping, the longest that fits, then one below the site's root; any
// other is read from the page's own folder first.
func (r *Resolver) templateCandidates(raw, baseDir string) []string {
	raw = strings.ReplaceAll(raw, "\\", "/")
	trimmed := strings.TrimPrefix(raw, "/")
	rel := filepath.FromSlash(trimmed)
	local := filepath.Join(baseDir, rel)

	var mapped, site []string

	for _, m := range r.templateMappings(baseDir) {
		if len(trimmed) > len(m.name) && trimmed[len(m.name)] == '/' && strings.EqualFold(trimmed[:len(m.name)], m.name) {
			mapped = append(mapped, filepath.Join(m.dir, filepath.FromSlash(trimmed[len(m.name)+1:])))
		}
	}

	// A first segment naming the package a box.json above says this is, as
	// slugRoot reads a dot-path: coldbox-platform includes
	// "/coldbox/system/exceptions/BugReport-Public.cfm" from its own
	// system/Bootstrap.cfc, a mapping only an installed copy has.
	if seg, rest, ok := strings.Cut(trimmed, "/"); ok && seg != "" {
		if root, _ := r.slugRoot(seg+".x", baseDir); root != "" {
			mapped = append(mapped, filepath.Join(root, filepath.FromSlash(rest)))
		}
	}

	if appDir := r.FindApplicationRoot(baseDir); appDir != "" {
		site = append(site, filepath.Join(appDir, rel))
	}

	// Last, a first segment naming a workspace folder: see inFolderNamed.
	roots := make([]string, 0, len(r.WorkspaceFolders)+1)
	for _, root := range r.WorkspaceFolders {
		roots = append(roots, filepath.Join(root, rel))
	}

	roots = append(roots, cfpath.InFolderNamed(r.WorkspaceFolders, trimmed)...)

	if trimmed != raw {
		return slices.Concat(mapped, site, roots, []string{local})
	}

	return slices.Concat([]string{local}, site, mapped, roots)
}

type templateMapping struct{ name, dir string }

// templateMappings is the mappings a page in baseDir has, by their names
// without the slashes around them, the longest first.
func (r *Resolver) templateMappings(baseDir string) []templateMapping {
	mappings := r.EffectiveMappings(baseDir)
	out := make([]templateMapping, 0, len(mappings))

	for name, dir := range mappings {
		if name = strings.Trim(strings.ReplaceAll(name, "\\", "/"), "/"); name != "" {
			out = append(out, templateMapping{name, dir})
		}
	}

	slices.SortFunc(out, func(a, b templateMapping) int {
		return cmp.Or(cmp.Compare(len(b.name), len(a.name)), strings.Compare(a.name, b.name))
	})

	return out
}

// TemplateEntry is a template, or a folder of them, that a template path can
// go on to.
type TemplateEntry struct {
	Name string
	// Path is the file or folder, or "" for a mapping's name of which this is
	// only the first part.
	Path string
	Dir  bool
}

// TemplateEntries is what can follow folder, the part of a template path up to
// its last "/" ("" for the page's own folder), in a page in baseDir: the
// templates and folders there, by name, each the one TemplatePath would find.
func (r *Resolver) TemplateEntries(folder, baseDir string) []TemplateEntry {
	dirs := []string{baseDir}
	if folder != "" {
		dirs = r.templateCandidates(folder, baseDir)
	}

	// Below the page's own folder is not where a rooted path is looked for.
	if len(dirs) > 0 && (folder == "/" || folder == "\\") {
		dirs = dirs[:len(dirs)-1]
	}

	seen := map[string]bool{}

	var out []TemplateEntry

	add := func(e TemplateEntry) {
		if key := strings.ToLower(e.Name); !seen[key] {
			seen[key] = true

			out = append(out, e)
		}
	}

	// The mappings under a rooted folder: `/`, or `/a/` for the mapping /a/b.
	normalized := strings.ReplaceAll(folder, "\\", "/")
	if at := strings.Trim(normalized, "/"); strings.HasPrefix(normalized, "/") {
		for _, m := range r.templateMappings(baseDir) {
			rest := m.name

			if at != "" {
				if len(rest) <= len(at) || rest[len(at)] != '/' || !strings.EqualFold(rest[:len(at)], at) {
					continue
				}

				rest = rest[len(at)+1:]
			}

			first, _, more := strings.Cut(rest, "/")
			if more {
				add(TemplateEntry{Name: first, Dir: true})
			} else {
				add(TemplateEntry{Name: first, Path: m.dir, Dir: true})
			}
		}
	}

	for _, dir := range dirs {
		entries, err := r.fs().ReadDir(dir)
		if err != nil {
			continue
		}

		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}

			path := filepath.Join(dir, name)

			isDir := e.IsDir()
			if e.Type()&os.ModeSymlink != 0 {
				info, err := r.fs().Stat(path)
				isDir = err == nil && info.IsDir()
			}

			if isDir || isTemplateName(name) {
				add(TemplateEntry{Name: name, Path: path, Dir: isDir})
			}
		}
	}

	slices.SortFunc(out, func(a, b TemplateEntry) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })

	return out
}

// isTemplateName reports whether a file is one a page includes: a CFML
// template, or a fragment of HTML.
func isTemplateName(name string) bool {
	switch ext := strings.ToLower(filepath.Ext(name)); ext {
	case ".cfm", ".cfml", ".cfs", ".html", ".htm", ".inc":
		return true
	default:
		return false
	}
}
