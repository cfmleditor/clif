package cfdebug

import (
	"bufio"
	"bytes"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/vfs"
)

// LocalPath finds a template's source on this machine: the path as the
// server knows it after the path maps, then under each source root by its
// trailing segments (the whole relative path first, the file name last).
// It returns "" when nothing is found.
func (s *Session) LocalPath(src string) string {
	return localPath(src, s.opts.PathMaps, s.opts.SourceRoots)
}

// ResolveLocal is LocalPath without a session, for a debugger of another
// engine: it finds src on this machine through path maps and source roots.
func ResolveLocal(src string, maps []PathMap, roots []string) string {
	return localPath(src, maps, roots)
}

func localPath(src string, maps []PathMap, roots []string) string {
	if src == "" {
		return ""
	}

	slashed := strings.ReplaceAll(strings.TrimSpace(src), "\\", "/")
	if slices.Contains(splitPathSegs(slashed), "..") {
		return ""
	}

	srcClean := path.Clean(slashed)
	srcSegs := splitPathSegs(srcClean)

	for _, m := range SpecificFirst(maps, func(m PathMap) string { return m.Remote }) {
		remClean := path.Clean(strings.ReplaceAll(strings.TrimSpace(m.Remote), "\\", "/"))
		if remClean == "." || remClean == "" {
			continue
		}

		if strings.HasPrefix(srcClean, "/") != strings.HasPrefix(remClean, "/") {
			continue
		}

		remSegs := splitPathSegs(remClean)

		if matchPrefixFold(srcSegs, remSegs) {
			rest := filepath.Join(srcSegs[len(remSegs):]...)
			if p := filepath.Join(m.Local, rest); isFile(p) {
				return p
			}
		}
	}

	if isFile(src) {
		return src
	}

	for _, root := range roots {
		for i := range srcSegs {
			if p := filepath.Join(root, filepath.Join(srcSegs[i:]...)); isFile(p) {
				return p
			}
		}
	}

	return ""
}

// SpecificFirst orders path maps so that, of two whose side matches a path, the
// longer comes first: a folder mapped on its own inside a mapped root is found
// by its own mapping, whichever was written first. Equals keep their order.
func SpecificFirst(maps []PathMap, side func(PathMap) string) []PathMap {
	depth := func(m PathMap) int {
		return len(splitPathSegs(path.Clean(strings.ReplaceAll(strings.TrimSpace(side(m)), "\\", "/"))))
	}

	out := slices.Clone(maps)
	slices.SortStableFunc(out, func(a, b PathMap) int { return depth(b) - depth(a) })

	return out
}

func splitPathSegs(clean string) []string {
	trimmed := strings.Trim(clean, "/")
	if trimmed == "" || trimmed == "." {
		return nil
	}

	return strings.Split(trimmed, "/")
}

func matchPrefixFold(segs, prefix []string) bool {
	if len(prefix) > len(segs) {
		return false
	}

	for i := range prefix {
		if !strings.EqualFold(segs[i], prefix[i]) {
			return false
		}
	}

	return true
}

func isFile(p string) bool {
	fi, err := os.Stat(p)

	return err == nil && fi.Mode().IsRegular()
}

type srcStamp struct {
	size int64
	mod  int64
}

type srcCopy struct {
	stamp srcStamp
	lines []string
}

// SourceLines returns a local file's lines, cached. The file is read through
// vfs.ReadRegular, as every file clif reads is.
func (s *Session) SourceLines(local string) ([]string, error) {
	s.srcMu.Lock()
	defer s.srcMu.Unlock()

	// A template is edited while it is being debugged: a cached copy counts only
	// while the file is as it was (same size and modification time).
	var stamp srcStamp

	if fi, err := os.Stat(local); err == nil {
		stamp = srcStamp{size: fi.Size(), mod: fi.ModTime().UnixNano()}
	}

	if c, ok := s.srcCache[local]; ok && c.stamp == stamp {
		return c.lines, nil
	}

	lines, err := ReadSourceLines(local)
	if err != nil {
		return nil, err
	}

	const maxSrcCache = 256
	if len(s.srcCache) >= maxSrcCache {
		clear(s.srcCache)
	}

	s.srcCache[local] = srcCopy{stamp: stamp, lines: lines}

	return lines, nil
}

// ReadSourceLines reads a local file's lines, through vfs.ReadRegular.
func ReadSourceLines(local string) ([]string, error) {
	data, err := vfs.ReadRegular(local)
	if err != nil {
		return nil, err
	}

	var lines []string

	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64<<10), len(data)+1)

	for sc.Scan() {
		lines = append(lines, sc.Text())
	}

	return lines, sc.Err()
}
