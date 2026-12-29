//go:build !wasm

package daemon

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"
)

// SocketPath returns the Unix socket path for this project's daemon, as
// served by this build of clif.
//
// The path names the build as well as the project. A daemon outlives the
// editor that started it while any other editor is connected, so it used to
// go on serving every editor started afterwards, including ones launched
// from a rebuilt or upgraded binary: they proxied into the old process and
// ran its code and its reading of the config, with nothing to say so. Keyed
// on the build, a new binary starts a daemon of its own, and the old one
// serves the editors it already has until they close.
func (c *Config) SocketPath() string { return c.socketPathFor(buildKey()) }

func (c *Config) socketPathFor(key string) string {
	return filepath.Join(socketDir(), c.socketPrefix()+"-"+key+".sock")
}

// socketPrefix is the part of every socket name this project's daemons share,
// whatever build serves them.
//
// It names the config file as well as workspaceName. The name is in a file
// that is committed, so two checkouts of a project (a git worktree, a second
// clone) have the same one: keyed on it alone they shared a daemon and its
// index, and go-to-definition in one opened the other's files. The path is the
// resolved one, so a project opened through a symlink is still one project.
func (c *Config) socketPrefix() string {
	key := c.Name

	if c.Path != "" {
		path := c.Path
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			path = resolved
		}

		key += "\x00" + path
	}

	h := sha256.Sum256([]byte(key))

	return fmt.Sprintf("cfmleditor-%x", h[:8])
}

// RunningSocketPaths returns the sockets this project's daemons, of any build,
// may be serving: this build's first, then the others newest first. A client
// that joins whatever daemon is running (the MCP bridge) tries them in turn.
func (c *Config) RunningSocketPaths() []string {
	own := c.SocketPath()

	matches, _ := filepath.Glob(filepath.Join(socketDir(), c.socketPrefix()+"*.sock"))

	type found struct {
		path string
		mod  int64
	}

	var others []found

	for _, m := range matches {
		if m == own {
			continue
		}

		if fi, err := os.Lstat(m); err == nil && fi.Mode()&os.ModeSocket != 0 {
			others = append(others, found{m, fi.ModTime().UnixNano()})
		}
	}

	slices.SortFunc(others, func(a, b found) int { return cmp.Compare(b.mod, a.mod) })

	out := make([]string, 0, 1+len(others))
	out = append(out, own)

	for _, o := range others {
		out = append(out, o.path)
	}

	return out
}

// PruneStaleSockets removes this project's socket files that no daemon
// answers on, other than keep: one per build that has served the project and
// exited without unlinking it (a crash, a kill). A socket that accepts a
// connection is left alone, whatever build serves it.
func (c *Config) PruneStaleSockets(keep string) {
	for _, p := range c.RunningSocketPaths() {
		if p == keep || checkSocket(p) != nil {
			continue
		}

		d := net.Dialer{Timeout: 500 * time.Millisecond}

		conn, err := d.DialContext(context.Background(), "unix", p)
		if err == nil {
			_ = conn.Close()

			continue
		}

		_ = os.Remove(p)
	}
}

// buildKey identifies the running binary: its resolved path, size and
// modification time. Two builds of one version (a developer's rebuilds) differ,
// and every process started from one binary agrees.
var buildKey = sync.OnceValue(func() string {
	exe, err := os.Executable()
	if err != nil {
		return "unknown"
	}

	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}

	fi, err := os.Stat(exe)
	if err != nil {
		return "unknown"
	}

	h := sha256.Sum256(fmt.Appendf(nil, "%s|%d|%d", exe, fi.Size(), fi.ModTime().UnixNano()))

	return hex.EncodeToString(h[:4])
})

// socketDir is a directory only this user should be able to reach:
// XDG_RUNTIME_DIR or LOCALAPPDATA, which are each one user's, or else a
// directory named for the uid under the temp folder. The temp folder is
// per-user on macOS but is the shared /tmp on Linux without XDG_RUNTIME_DIR
// (an ssh session without pam_systemd, a container), where one name for every
// user let whoever created it first own every daemon's socket. The uid keeps
// users out of each other's way; prepareSocketDir and checkSocket are what
// make it safe.
func socketDir() string {
	switch runtime.GOOS {
	case "windows":
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			return filepath.Join(d, "clif")
		}

		if d := os.Getenv("USERPROFILE"); d != "" {
			return filepath.Join(d, "AppData", "Local", "clif")
		}

		return filepath.Join(os.TempDir(), "clif")
	case "darwin":
	default:
		if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
			return filepath.Join(d, "clif")
		}
	}

	return shortEnough(filepath.Join(os.TempDir(), fmt.Sprintf("clif-%d", os.Getuid())))
}

// socketPathLimit is the longest Unix socket path macOS takes, the shortest of
// the systems clif runs on.
const socketPathLimit = 103

// shortEnough is dir, or a directory of the same name under /tmp when a
// socket's path in dir would be too long to listen on: macOS's temp folder
// leaves room for a user id of five digits, and one from a company directory has
// ten. prepareSocketDir checks whose it is, wherever it is.
func shortEnough(dir string) string {
	if len(dir)+len("/cfmleditor-0123456789abcdef-01234567.sock") <= socketPathLimit {
		return dir
	}

	return "/tmp/" + filepath.Base(dir)
}
