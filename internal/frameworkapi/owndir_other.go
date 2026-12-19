//go:build !unix

package frameworkapi

import "os"

// ownDir reports whether dir is a directory, not a link to one. The temporary
// directory here is the user's own.
func ownDir(dir string) bool {
	info, err := os.Lstat(dir)

	return err == nil && info.IsDir()
}
