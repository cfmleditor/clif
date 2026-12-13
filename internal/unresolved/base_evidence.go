package unresolved

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/frameworkapi"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/vfs"
)

type baseMethod struct {
	name      string
	qualified bool
}

// A moved base may now sit between the named package directory and
// the caller. Keep this separate from path resolution and mappings.
func (a *annotator) baseEvidence(c *Call, fsys vfs.FS, confidence bool) {
	if a.resolver.Index == nil || !strings.EqualFold(a.pr.Extends, c.Function) || c.Text != "extends "+a.pr.Extends {
		return
	}

	parts := strings.Split(c.Function, ".")
	if len(parts) < 2 {
		return
	}

	name, folder := parts[len(parts)-1], parts[len(parts)-2]
	if name == "" || folder == "" || strings.ContainsAny(c.Function, "/\\#|") {
		return
	}

	matches := a.enclosingBases(name, folder)
	for _, path := range matches {
		basis := []string{"Same component name in an enclosing directory under " + folder}

		root := a.baseRoot(path)

		complete := root != ""
		if !complete {
			basis = append(basis, "Candidate ancestry incomplete or cyclic")
		}

		supported, missing, extra := a.baseCoverage(fsys, path, root, c.baseMethods)
		basis = append(basis, extra...)

		basis = append(basis, fmt.Sprintf("%d of %d unchecked calls match visible methods", supported, c.Unchecked))
		if len(missing) > 0 {
			basis = append(basis, "Unmatched methods: "+strings.Join(missing, ", "))
		}

		basis = append(basis, "Runtime mapping unverified")

		c.Candidates = append(c.Candidates, Candidate{File: path, Confidence: ConfidenceLow, Basis: basis})
		if confidence && len(matches) == 1 && complete && supported == c.Unchecked {
			c.Inference = inferred(ConfidenceLow, "relocated-base", path, basis...)
		}
	}

	c.CandidateCount = len(c.Candidates)
}

func (a *annotator) enclosingBases(name, folder string) []string {
	paths := a.resolver.Index.FindFilesByBasename(name)

	var matches []string

	for _, path := range paths {
		if frameworkapi.IsStub(path) || pathKey(path) == pathKey(a.file) {
			continue
		}

		dir := filepath.Dir(path)

		rel, ok := relativePath(dir, a.file)
		if !ok || isOutside(rel) {
			continue
		}

		for parent := filepath.Dir(dir); parent != filepath.Dir(parent); parent = filepath.Dir(parent) {
			if strings.EqualFold(filepath.Base(parent), folder) {
				matches = append(matches, path)

				break
			}
		}
	}

	slices.Sort(matches)

	return matches
}

// The ordinary missing-base check stops at cycles. A proposal must
// reach an actual end of the declared chain without revisiting the caller.
func (a *annotator) baseRoot(path string) string {
	seen := map[string]bool{pathKey(a.file): true}
	for path != "" {
		key := pathKey(path)
		if seen[key] || frameworkapi.IsStub(path) {
			return ""
		}

		seen[key] = true

		base, known := a.resolver.Index.ExtendsForFile(cfpath.ToURI(path))
		if !known {
			return ""
		}

		if base == "" {
			return path
		}

		path = a.resolver.ComponentPath(base, filepath.Dir(path))
	}

	return ""
}

func (a *annotator) baseCoverage(fsys vfs.FS, path, root string, methods []baseMethod) (supported int, missing, extra []string) {
	counts := map[baseMethod]int{}
	for _, name := range methods {
		counts[name]++
	}

	var helpers []string
	if root != "" {
		helpers = a.resolver.WheelsTestHelpers(a.file, root)
	}

	for method, n := range counts {
		name := method.name
		if a.visibleMethods(fsys, path, []string{name}) {
			supported += n
		} else if owner := a.helperOwner(fsys, helpers, name); owner != "" && !method.qualified {
			supported += n

			extra = append(extra, name+" declared by "+owner)
		} else {
			missing = append(missing, name)
		}
	}

	slices.Sort(missing)
	slices.Sort(extra)

	return supported, slices.Compact(missing), extra
}

func (a *annotator) helperOwner(fsys vfs.FS, helpers []string, name string) string {
	if len(helpers) == 0 {
		return ""
	}

	owner := ""

	for _, def := range a.resolver.Index.Lookup(name) {
		if !def.URI.IsFile() {
			continue
		}

		file := fileuri.Path(def.URI)

		if !slices.ContainsFunc(helpers, func(h string) bool { return cfpath.SamePath(h, file) }) {
			continue
		}

		if owner != "" || !a.visibleMethods(fsys, file, []string{name}) {
			return ""
		}

		owner = file
	}

	return owner
}
