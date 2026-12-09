package fileuri

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"go.lsp.dev/uri"
)

func TestFromSpellsTheDriveInUpperCase(t *testing.T) {
	for _, in := range []string{`file:///c%3A/x/A.cfc`, `file:///C:/x/A.cfc`, `file://c:\x\A.cfc`, `file://C:/x/A.cfc`} {
		if got := FromFor(uri.PlatformWindows, in); got != `C:\x\A.cfc` {
			t.Errorf("FromFor(windows, %q) = %q, want C:\\x\\A.cfc", in, got)
		}
	}

	if got := FromFor(uri.PlatformPOSIX, "file:///c/x.cfc"); got != "/c/x.cfc" {
		t.Errorf("a POSIX path changed: %q", got)
	}
}

// handBuilt matches the conversions this package replaces: string(uri.File(path)),
// and trimming or cutting the scheme off a URI. Both are right for a plain
// POSIX path only, so on Windows a file named both ways was two files.
var handBuilt = regexp.MustCompile(`"file://"\s*\+|(Trim|Cut)Prefix\([^)]*"file://"`)

// TestNoOtherPackageConvertsByHand keeps every conversion in this package:
// each one written elsewhere was a Windows bug that no Linux run could see.
func TestNoOtherPackageConvertsByHand(t *testing.T) {
	root := filepath.Join("..", "..")

	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return err
			}

			if filepath.Base(filepath.Dir(p)) == "fileuri" {
				return nil
			}

			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}

			for i, line := range strings.Split(string(data), "\n") {
				if trimmed := strings.TrimSpace(line); strings.HasPrefix(trimmed, "//") {
					continue
				}

				if handBuilt.MatchString(line) {
					t.Errorf("%s:%d converts a file URI by hand; use fileuri.To or fileuri.From: %s", p, i+1, strings.TrimSpace(line))
				}
			}

			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
