package path

import (
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

// fakeDirEntry is a minimal fs.DirEntry for caseSensitiveFS.
type fakeDirEntry struct{ name string }

func (e fakeDirEntry) Name() string               { return e.name }
func (e fakeDirEntry) IsDir() bool                { return false }
func (e fakeDirEntry) Type() fs.FileMode          { return 0 }
func (e fakeDirEntry) Info() (fs.FileInfo, error) { return nil, nil }

// caseSensitiveFS is a minimal in-memory vfs.FS that treats file/directory names as
// case-sensitive, regardless of the host OS. Real disks vary (APFS/NTFS are
// case-insensitive by default, ext4 is not), so this makes the case-insensitivity
// behavior of ResolvePath deterministic and platform-independent to test.
type caseSensitiveFS struct {
	// dirs maps an exact-case directory path to the exact-case entry names within it.
	dirs map[string][]string
}

func (f *caseSensitiveFS) ReadFile(string) ([]byte, error) { return nil, os.ErrNotExist }

func (f *caseSensitiveFS) Stat(path string) (fs.FileInfo, error) {
	dir := filepath.Dir(path)
	base := filepath.Base(path)

	if slices.Contains(f.dirs[dir], base) {
		return nil, nil
	}

	return nil, os.ErrNotExist
}

func (f *caseSensitiveFS) ReadDir(path string) ([]fs.DirEntry, error) {
	entries, ok := f.dirs[path]
	if !ok {
		return nil, os.ErrNotExist
	}

	out := make([]fs.DirEntry, len(entries))
	for i, e := range entries {
		out[i] = fakeDirEntry{name: e}
	}

	return out, nil
}

func (f *caseSensitiveFS) Walk(string, filepath.WalkFunc) error { return nil }

var _ vfs.FS = (*caseSensitiveFS)(nil)

func TestResolvePath_Found(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "models")
	_ = os.MkdirAll(sub, 0o755)
	_ = os.WriteFile(filepath.Join(sub, "User.cfc"), []byte("component {}"), 0o644)

	got := ResolvePath("models.User", dir, nil)
	want := filepath.Join(sub, "User.cfc")

	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestResolvePath_NotFound(t *testing.T) {
	got := ResolvePath("no.Such", t.TempDir(), nil)
	if got != "" {
		t.Errorf("expected empty, got %q", got)
	}
}

func TestResolvePath_Mapping(t *testing.T) {
	dir := t.TempDir()
	libDir := filepath.Join(dir, "lib")
	_ = os.MkdirAll(libDir, 0o755)
	_ = os.WriteFile(filepath.Join(libDir, "Helper.cfc"), []byte("component {}"), 0o644)

	mappings := map[string]string{"mylib": libDir}
	got := ResolvePath("mylib.Helper", t.TempDir(), mappings)
	want := filepath.Join(libDir, "Helper.cfc")

	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestResolvePath_MappingNestedPath(t *testing.T) {
	dir := t.TempDir()
	libDir := filepath.Join(dir, "lib", "sub")
	_ = os.MkdirAll(libDir, 0o755)
	_ = os.WriteFile(filepath.Join(libDir, "Thing.cfc"), []byte("component {}"), 0o644)

	mappings := map[string]string{"mylib": filepath.Join(dir, "lib")}
	got := ResolvePath("mylib.sub.Thing", t.TempDir(), mappings)
	want := filepath.Join(libDir, "Thing.cfc")

	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestResolvePath_CaseInsensitiveNestedSegments verifies that ResolvePath tolerates a case
// mismatch in every segment of a multi-level dot-path, not just the final filename — on a
// case-sensitive filesystem, a mismatch in an intermediate directory segment previously broke
// resolution entirely (the single whole-path Stat failed before any correction could run).
func TestResolvePath_CaseInsensitiveNestedSegments(t *testing.T) {
	orig := DefaultFS
	defer func() { DefaultFS = orig }()

	DefaultFS = &caseSensitiveFS{
		dirs: map[string][]string{
			filepath.FromSlash("/root"):            {"Models"},
			filepath.FromSlash("/root/Models"):     {"Sub"},
			filepath.FromSlash("/root/Models/Sub"): {"Thing.cfc"},
		},
	}

	got := ResolvePath("models.sub.thing", filepath.FromSlash("/root"), nil)
	want := filepath.FromSlash("/root/Models/Sub/Thing.cfc")

	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestResolvePath_CaseInsensitiveMappingKey verifies that a mappings key is matched
// case-insensitively, matching CFML's traditional case-insensitive component-path semantics.
func TestResolvePath_CaseInsensitiveMappingKey(t *testing.T) {
	orig := DefaultFS
	defer func() { DefaultFS = orig }()

	DefaultFS = &caseSensitiveFS{
		dirs: map[string][]string{
			filepath.FromSlash("/lib"): {"Helper.cfc"},
		},
	}

	mappings := map[string]string{"MyLib": filepath.FromSlash("/lib")}
	got := ResolvePath("mylib.Helper", "/unused", mappings)
	want := filepath.FromSlash("/lib/Helper.cfc")

	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestCfcNameFromURI_PercentEncoded guards against a production bug where
// LSP clients percent-encode special characters in file URIs (e.g. "$" in
// Java inner-class-derived filenames like IndexWriterConfig$OpenMode.cfc
// becomes "%24"). Without decoding, the extracted entity name kept the raw
// "%24" and stat-based lookups against it failed with "no such file or
// directory" even though the real file existed.
func TestCfcNameFromURI_PercentEncoded(t *testing.T) {
	got := CfcNameFromURI("file:///Users/x/javastubs/IndexWriterConfig%24OpenMode.cfc")
	want := "IndexWriterConfig$OpenMode"

	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestCfcNameFromURI_PlainPath(t *testing.T) {
	got := CfcNameFromURI("file:///Users/x/models/User.cfc")
	want := "User"

	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestResolvePath_AMappingNameWithSeveralSegments: `/modules/wheels` beside
// `/modules` is how cfwheels' CLI tests map its module, and the lookup by a
// path's first segment could only ever find `/modules`. The longest mapping
// that prefixes the path wins, as the engine's does, and a path under the
// shorter one alone still resolves through it.
func TestResolvePath_AMappingNameWithSeveralSegments(t *testing.T) {
	dir := t.TempDir()

	for p, src := range map[string]string{
		"lucli/services/Scaffold.cfc": "component {}",
		"tests/_modules/Base.cfc":     "component {}",
	} {
		full := filepath.Join(dir, filepath.FromSlash(p))
		_ = os.MkdirAll(filepath.Dir(full), 0o755)
		_ = os.WriteFile(full, []byte(src), 0o644)
	}

	mappings := map[string]string{
		"modules":         filepath.Join(dir, "tests", "_modules"),
		"/modules/wheels": filepath.Join(dir, "lucli"),
	}

	if got, want := ResolvePath("modules.wheels.services.Scaffold", t.TempDir(), mappings), filepath.Join(dir, "lucli", "services", "Scaffold.cfc"); got != want {
		t.Errorf("nested: got %q, want %q", got, want)
	}

	if got, want := ResolvePath("modules.Base", t.TempDir(), mappings), filepath.Join(dir, "tests", "_modules", "Base.cfc"); got != want {
		t.Errorf("single: got %q, want %q", got, want)
	}
}

// cleaned is filepath.Clean for every path, including the ones it must leave to it.
func TestCleanedIsFilepathClean(t *testing.T) {
	pieces := []string{"/", "a", "B", ".", "..", "...", ".git", "x.cfc", "//", "/./", "/../", " ", "a b", "", "~", "-", "\\"}
	r := rand.New(rand.NewSource(5))

	clean := 0

	for range 50000 {
		var b strings.Builder

		for range 1 + r.Intn(7) {
			b.WriteString(pieces[r.Intn(len(pieces))])
		}

		p := b.String()
		if got, want := cleaned(p), filepath.Clean(p); got != want {
			t.Fatalf("cleaned(%q) = %q, filepath.Clean says %q", p, got, want)
		}

		if filepath.Clean(p) == p {
			clean++
		}
	}

	if clean < 2000 {
		t.Errorf("only %d of the paths were already clean: the generator does not exercise the fast path", clean)
	}
}

func TestUnderComparesSlashed(t *testing.T) {
	for _, c := range []struct {
		path, dir, rel string
		ok             bool
	}{
		{"/p/models/User.cfc", "/p", "models/User.cfc", true},
		{"/p/models/User.cfc", "/p/", "models/User.cfc", true},
		{"/pp/User.cfc", "/p", "", false},
		{"/p", "/p", "", false},
		{"/p/x.cfc", "", "", false},
	} {
		rel, ok := Under(filepath.FromSlash(c.path), filepath.FromSlash(c.dir))
		if rel != c.rel || ok != c.ok {
			t.Errorf("Under(%q, %q) = %q, %v; want %q, %v", c.path, c.dir, rel, ok, c.rel, c.ok)
		}
	}
}
