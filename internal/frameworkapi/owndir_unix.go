//go:build unix

package frameworkapi

import (
	"os"
	"syscall"
)

// ownDir reports whether dir is a directory, not a link to one, that this user
// owns and no one else can open.
func ownDir(dir string) bool {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return false
	}

	st, ok := info.Sys().(*syscall.Stat_t)

	return ok && int(st.Uid) == os.Getuid()
}
