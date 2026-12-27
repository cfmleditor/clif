package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/cfmleditor/clif/internal/vfs"
)

// git runs git in repo and returns its stdout, or an error carrying its stderr.
func git(repo string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(context.Background(), "git", append([]string{"-C", repo}, args...)...) //nolint:gosec // git with fixed subcommands; a ref or path is one argument, never shell text

	var stderr bytes.Buffer

	cmd.Stderr = &stderr

	out, err := cmd.Output()
	if err != nil {
		if _, ok := errors.AsType[*exec.ExitError](err); ok {
			return nil, fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(stderr.String()))
		}

		return nil, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}

	return out, nil
}

// gitTopLevel is the root of the repository holding dir.
func gitTopLevel(dir string) (string, error) {
	out, err := git(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("not in a git repository (%w)", err)
	}

	return asReached(filepath.FromSlash(strings.TrimSpace(string(out))), dir), nil
}

// asReached is repo, which git gives by its real path, as dir names it, when
// dir is in it and reached through a symlink above it: the config, the report
// and the baseline all go by that name. A staged finding was under none of them
// in such a project, and the hook blocked a commit without saying what for.
func asReached(repo, dir string) string {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return repo
	}

	rel, err := filepath.Rel(repo, resolved)
	if err != nil {
		return repo
	}

	named := filepath.Clean(dir)
	if rel != "." {
		above, ok := strings.CutSuffix(named, string(filepath.Separator)+rel)
		if !ok {
			return repo
		}

		named = above
	}

	if !sameFile(named, repo) {
		return repo
	}

	return named
}

// sameFile reports whether two paths are one file or directory on disk,
// however each is spelled.
func sameFile(a, b string) bool {
	x, err := os.Stat(a)
	if err != nil {
		return false
	}

	y, err := os.Stat(b)

	return err == nil && os.SameFile(x, y)
}

// gitPaths turns git's NUL-separated, repository-relative names into absolute
// paths. -z keeps a name with a space, or a non-ASCII one, as it is.
func gitPaths(repo string, out []byte) []string {
	var paths []string

	for name := range strings.SplitSeq(string(out), "\x00") {
		if name != "" {
			paths = append(paths, filepath.Join(repo, filepath.FromSlash(name)))
		}
	}

	return paths
}

// diffTheSameWay are options git diff reads from the user's settings unless told:
// with diff.renames off a renamed file was new, and each of its lines added.
//
// A type change ("T") is a symlink or a submodule replaced by a file.
func diffTheSameWay(args ...string) []string {
	return append([]string{"diff", "--find-renames", "--diff-filter=ACMRT", "--ignore-submodules=all"}, args...)
}

// gitStagedFiles are the files staged in repo, added, copied, modified or
// renamed: a deleted file has nothing to lint, and neither has a submodule,
// whatever its name ends in.
func gitStagedFiles(repo string) ([]string, error) {
	out, err := git(repo, diffTheSameWay("--cached", "--name-only", "-z")...)
	if err != nil {
		return nil, err
	}

	return gitPaths(repo, out), nil
}

// gitChangedFiles are the files changed between ref's merge base with HEAD and
// HEAD, as a pull request's diff reads.
func gitChangedFiles(repo, ref string) ([]string, error) {
	if err := checkRef(ref); err != nil {
		return nil, err
	}

	out, err := git(repo, diffTheSameWay("--name-only", "-z", ref+"...HEAD")...)
	if err != nil {
		// What a CI job that fetched one commit gets.
		if strings.Contains(err.Error(), "no merge base") {
			err = fmt.Errorf("%w; in a shallow clone, fetch more history (git fetch --unshallow, or fetch-depth: 0 for actions/checkout)", err)
		}

		return nil, err
	}

	return gitPaths(repo, out), nil
}

// checkRef refuses a ref git would read as an option. "--changed
// --output=/some/file" makes the argument "--output=/some/file...HEAD", which
// git diff takes as --output and writes the diff to that file. A ref never
// starts with '-' (git check-ref-format refuses one), so nothing real is lost.
func checkRef(ref string) error {
	if strings.HasPrefix(ref, "-") {
		return fmt.Errorf("--changed %q: a ref cannot start with '-'", ref)
	}

	return nil
}

// gitStagedContent is path's content in the index.
func gitStagedContent(repo, path string) ([]byte, error) {
	rel, err := filepath.Rel(repo, path)
	if err != nil {
		return nil, err
	}

	data, err := git(repo, "show", ":"+filepath.ToSlash(rel))

	return vfs.TrimBOM(data), err
}

// gitAddedLines are the lines each file gains or changes, by absolute path and
// 1-based line: staged ones, or those since ref's merge base with HEAD. A
// finding outside them was already there before the change.
//
// A .gitattributes can say -diff, or name a filter that shows a file as other
// text: git then gives no lines, or another file's, and every finding was
// dropped as untouched. --text and --no-textconv ask for the file's own.
//
// diff.interHunkContext joins hunks near each other, with the lines between
// them, which the change does not touch.
func gitAddedLines(repo string, staged bool, ref string) (map[string]map[int]bool, error) {
	args := diffTheSameWay("--no-color", "--no-ext-diff", "--no-textconv", "--text", "--src-prefix=a/", "--dst-prefix=b/", "-U0", "--inter-hunk-context=0")
	if staged {
		args = append(args, "--cached")
	} else {
		if err := checkRef(ref); err != nil {
			return nil, err
		}

		args = append(args, ref+"...HEAD")
	}

	out, err := git(repo, args...)
	if err != nil {
		return nil, err
	}

	return parseAddedLines(repo, string(out)), nil
}

// parseAddedLines reads a unified diff with no context: the "+++ b/<path>"
// line names the file, and each "@@ -a,b +c,d @@" hunk adds lines c to c+d-1
// (d is 1 when left out, and 0 for a hunk that only removes).
func parseAddedLines(repo, diff string) map[string]map[int]bool {
	added := map[string]map[int]bool{}

	var file string

	for line := range strings.SplitSeq(diff, "\n") {
		// Left on a header, the "\r" of a CRLF diff was part of the file's name.
		line = strings.TrimSuffix(line, "\r")

		switch {
		case strings.HasPrefix(line, "diff --git "):
			file = ""
		case file == "" && strings.HasPrefix(line, "+++ "):
			// Git terminates unquoted names containing spaces with a tab.
			// A literal tab in the name is escaped inside a quoted header.
			name := strings.TrimSuffix(strings.TrimPrefix(line, "+++ "), "\t")
			if name == "/dev/null" {
				file = ""

				continue
			}

			// git quotes a name with unusual characters, C-style.
			if unq, err := strconv.Unquote(name); err == nil {
				name = unq
			}

			file = filepath.Join(repo, filepath.FromSlash(strings.TrimPrefix(name, "b/")))
		case strings.HasPrefix(line, "@@ ") && file != "":
			start, count, ok := hunkNewRange(line)
			if !ok {
				continue
			}

			if added[file] == nil {
				added[file] = map[int]bool{}
			}

			for n := start; n < start+count; n++ {
				added[file][n] = true
			}
		}
	}

	return added
}

// hunkNewRange reads the new side of a hunk header, "+c,d" or "+c".
func hunkNewRange(header string) (start, count int, ok bool) {
	fields := strings.Fields(header)
	if len(fields) < 3 || !strings.HasPrefix(fields[2], "+") {
		return 0, 0, false
	}

	startText, countText, hasCount := strings.Cut(strings.TrimPrefix(fields[2], "+"), ",")

	start, err := strconv.Atoi(startText)
	if err != nil {
		return 0, 0, false
	}

	count = 1
	if hasCount {
		if count, err = strconv.Atoi(countText); err != nil {
			return 0, 0, false
		}
	}

	return start, count, true
}
