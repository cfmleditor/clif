// Package abspath resolves a path a user wrote (in Application.cfc, a
// .clif.json or a server's mapping config) against the directory it was
// written in.
//
// filepath.IsAbs alone decides that wrongly on Windows: /opt/cfml/vendor has
// no drive, so it is not absolute there, and joining it to the base gave
// C:\proj\opt\cfml\vendor, a directory that does not exist. Java's File, and
// so ColdFusion and Lucee, read a path rooted at a separator from the root of
// the current drive, as Windows itself does; this package reads it from the
// root of the base directory's drive. On every other platform a rooted path is
// an absolute one, and nothing changes.
package abspath

import (
	"path/filepath"
	"runtime"
)

// Rooted reports whether p names a place without reference to a base
// directory: an absolute path, or on Windows one rooted at a separator.
func Rooted(p string) bool {
	return rootedFor(runtime.GOOS, p)
}

func rootedFor(goos, p string) bool {
	if p == "" {
		return false
	}

	if p[0] == '/' {
		return true
	}

	if goos != "windows" {
		return false
	}

	return p[0] == '\\' || (runtime.GOOS == "windows" && filepath.IsAbs(p))
}

// From resolves p against base: an absolute path is kept, a rooted one
// (Windows) is taken on base's drive, and a relative one is joined to base.
func From(base, p string) string {
	if filepath.IsAbs(p) {
		return p
	}

	if Rooted(p) {
		return filepath.Clean(filepath.VolumeName(base) + filepath.FromSlash(p))
	}

	return filepath.Join(base, p)
}
