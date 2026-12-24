package daemon

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"testing"

	cfpath "github.com/cfmleditor/clif/internal/path"
)

func writeConfig(t *testing.T, dir, content string) {
	t.Helper()

	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(dir, ".cfmleditor.json"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFindConfigInDir(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, `{"workspaceName":"myproject"}`)

	cfg, err := FindConfig(dir)
	if err != nil {
		t.Fatal(err)
	}

	if cfg == nil || cfg.Name != "myproject" {
		t.Fatalf("expected myproject, got %+v", cfg)
	}
}

func TestFindConfigInParent(t *testing.T) {
	parent := t.TempDir()
	child := filepath.Join(parent, "sub")
	_ = os.MkdirAll(child, 0o755)

	writeConfig(t, parent, `{"workspaceName":"parentproj"}`)

	cfg, err := FindConfig(child)
	if err != nil {
		t.Fatal(err)
	}

	if cfg == nil || cfg.Name != "parentproj" {
		t.Fatalf("expected parentproj, got %+v", cfg)
	}
}

func TestFindConfigMissingName(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, `{"workspacePaths":["lib"]}`)

	cfg, _ := FindConfig(dir)
	if cfg == nil {
		t.Fatal("expected config with directory name fallback, got nil")
	}

	expected := dir
	if cfg.Name != expected {
		t.Fatalf("expected name %q, got %q", expected, cfg.Name)
	}
}

// TestFindConfigNoFile pins the answer every caller already tests for. It used
// to be a Config with an empty Path and the base name of dir as its Name, which
// made "found nothing" look exactly like "found something" — and since the
// socket path is a hash of Name, it keyed the daemon on the base name of the
// working directory.
func TestFindConfigNoFile(t *testing.T) {
	cfg, err := FindConfig(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	if cfg != nil {
		t.Fatalf("expected nil with no config file, got %+v", cfg)
	}
}

// TestSocketPathDoesNotCollideOnFolderName is the harm that fallback did. Two
// unrelated projects in folders with the same name shared one daemon, and so
// one index — one project's symbols answering the other's go-to-definition.
// With no config there is now no daemon at all; with one, the socket is keyed
// on a name the project chose or on the config's own absolute directory.
func TestSocketPathDoesNotCollideOnFolderName(t *testing.T) {
	a := filepath.Join(t.TempDir(), "app")
	b := filepath.Join(t.TempDir(), "app")

	writeConfig(t, a, `{}`)
	writeConfig(t, b, `{}`)

	cfgA, err := FindConfig(a)
	if err != nil || cfgA == nil {
		t.Fatalf("FindConfig(a) = %v, %v", cfgA, err)
	}

	cfgB, err := FindConfig(b)
	if err != nil || cfgB == nil {
		t.Fatalf("FindConfig(b) = %v, %v", cfgB, err)
	}

	if cfgA.SocketPath() == cfgB.SocketPath() {
		t.Errorf("two projects in folders both called %q share a socket: %s",
			filepath.Base(a), cfgA.SocketPath())
	}
}

// TestSocketPathIsStableForOneProject is the other half: the same project must
// keep reaching the same daemon, whichever directory under it the server starts
// in, or every editor window gets an index of its own.
func TestSocketPathIsStableForOneProject(t *testing.T) {
	root := t.TempDir()
	writeConfig(t, root, `{"workspaceName":"myproject"}`)

	nested := filepath.Join(root, "src", "models")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}

	top, err := FindConfig(root)
	if err != nil || top == nil {
		t.Fatalf("FindConfig(root) = %v, %v", top, err)
	}

	deep, err := FindConfig(nested)
	if err != nil || deep == nil {
		t.Fatalf("FindConfig(nested) = %v, %v", deep, err)
	}

	if top.SocketPath() != deep.SocketPath() {
		t.Errorf("the same project resolved to two sockets: %s and %s", top.SocketPath(), deep.SocketPath())
	}
}

// TestSocketPathTellsCheckoutsApart: workspaceName is committed with the
// project, so a second clone or a git worktree has the same one, and must not
// join the first one's daemon and index.
func TestSocketPathTellsCheckoutsApart(t *testing.T) {
	find := func(dir string) *Config {
		t.Helper()

		cfg, err := FindConfig(dir)
		if err != nil || cfg == nil {
			t.Fatalf("FindConfig(%s) = %v, %v", dir, cfg, err)
		}

		return cfg
	}

	root := t.TempDir()
	first, second := filepath.Join(root, "first"), filepath.Join(root, "second")

	writeConfig(t, first, `{"workspaceName":"myproject"}`)
	writeConfig(t, second, `{"workspaceName":"myproject"}`)

	a, b := find(first), find(second)
	if a.SocketPath() == b.SocketPath() {
		t.Errorf("two checkouts of one project share a socket: %s", a.SocketPath())
	}

	if slices.Contains(b.RunningSocketPaths(), a.SocketPath()) {
		t.Error("one checkout lists the other's daemon as its own")
	}

	// One checkout reached through a symlink is one project.
	link := filepath.Join(root, "link")
	if err := os.Symlink(first, link); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}

	if got := find(link).SocketPath(); got != a.SocketPath() {
		t.Errorf("a symlink to the checkout has a socket of its own: %s, want %s", got, a.SocketPath())
	}
}

func TestSocketPathDerivedFromName(t *testing.T) {
	a := &Config{Name: "alpha"}
	b := &Config{Name: "beta"}

	if a.SocketPath() == b.SocketPath() {
		t.Fatal("different names should produce different socket paths")
	}

	if a.SocketPath() != (&Config{Name: "alpha"}).SocketPath() {
		t.Fatal("same name should produce same socket path")
	}
}

func TestWorkspaceFolders(t *testing.T) {
	root := t.TempDir()
	sharedLib := filepath.Join(root, "shared-lib")
	_ = os.MkdirAll(sharedLib, 0o755)

	dir := filepath.Join(root, "project")
	writeConfig(t, dir, `{"workspaceName":"proj","workspacePaths":["../shared-lib","."]}`)
	cfg := &Config{Path: filepath.Join(dir, ".cfmleditor.json"), Name: "proj"}
	folders := cfg.WorkspaceFolders()

	if len(folders) != 2 {
		t.Fatalf("expected 2 folders, got %d: %v", len(folders), folders)
	}

	if folders[0] != sharedLib {
		t.Fatalf("got %q, want %q", folders[0], sharedLib)
	}

	if folders[1] != dir {
		t.Fatalf("got %q, want %q", folders[1], dir)
	}
}

func TestIndexGlobsResolvesBaseName(t *testing.T) {
	root := t.TempDir()
	sharedLib := filepath.Join(root, "shared-lib")
	_ = os.MkdirAll(sharedLib, 0o755)

	dir := filepath.Join(root, "project")
	writeConfig(t, dir, `{
		"workspaceName":"proj",
		"workspacePaths":["../shared-lib"],
		"workspaceIndexGlobs":["shared-lib/**/*.cfc"]
	}`)

	cfg := &Config{Path: filepath.Join(dir, ".cfmleditor.json"), Name: "proj"}
	globs := cfg.Resolved().IndexGlobs

	if len(globs) != 1 {
		t.Fatalf("expected 1 glob, got %d: %v", len(globs), globs)
	}

	expected := sharedLib + "/**/*.cfc"
	if globs[0] != expected {
		t.Fatalf("got %q, want %q", globs[0], expected)
	}
}

func TestIndexGlobsNilWhenNotDefined(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, `{"workspaceName":"proj","workspacePaths":["."]}`)
	cfg := &Config{Path: filepath.Join(dir, ".cfmleditor.json"), Name: "proj"}

	if globs := cfg.Resolved().IndexGlobs; globs != nil {
		t.Fatalf("expected nil, got %v", globs)
	}
}

func TestExpandGlobDoubleStar(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "models")
	_ = os.MkdirAll(sub, 0o755)
	_ = os.WriteFile(filepath.Join(root, "Top.cfc"), []byte(""), 0o644)
	_ = os.WriteFile(filepath.Join(sub, "Deep.cfc"), []byte(""), 0o644)
	_ = os.WriteFile(filepath.Join(sub, "skip.txt"), []byte(""), 0o644)

	matches := cfpath.ExpandGlob(root + "/**/*.cfc")
	sort.Strings(matches)

	if len(matches) != 2 {
		t.Fatalf("expected 2 matches, got %d: %v", len(matches), matches)
	}
}

func TestExpandGlobParentRefDoubleStar(t *testing.T) {
	root := t.TempDir()
	subDir := filepath.Join(root, "shared-lib", "sub")
	_ = os.MkdirAll(subDir, 0o755)
	_ = os.WriteFile(filepath.Join(root, "shared-lib", "Root.cfc"), []byte(""), 0o644)
	_ = os.WriteFile(filepath.Join(subDir, "Nested.cfc"), []byte(""), 0o644)

	pattern := filepath.Join(root, "shared-lib") + "/**/*.cfc"
	matches := cfpath.ExpandGlob(pattern)

	if len(matches) != 2 {
		t.Fatalf("expected 2 matches, got %d: %v", len(matches), matches)
	}
}

// An absolute workspacePaths entry names its folder as written; joining it onto
// the config's directory put it under that directory, where nothing is, and a
// scan from there indexed no files.
func TestAbsoluteWorkspacePathIsKept(t *testing.T) {
	root := t.TempDir()
	absLib := filepath.Join(root, "elsewhere", "abs-lib")
	relLib := filepath.Join(root, "rel-lib")

	for _, d := range []string{absLib, relLib} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	dir := filepath.Join(root, "project")
	writeConfig(t, dir, `{
		"workspaceName":"proj",
		"workspacePaths":[`+strconv.Quote(absLib)+`,"../rel-lib"],
		"workspaceIndexGlobs":["abs-lib/**/*.cfc","rel-lib/**/*.cfc"]
	}`)

	cfg := &Config{Path: filepath.Join(dir, ".cfmleditor.json"), Name: "proj"}

	folders := cfg.WorkspaceFolders()
	if want := []string{absLib, relLib}; !slices.Equal(folders, want) {
		t.Fatalf("WorkspaceFolders() = %v, want %v", folders, want)
	}

	globs := cfg.Resolved().IndexGlobs
	if want := []string{absLib + "/**/*.cfc", relLib + "/**/*.cfc"}; !slices.Equal(globs, want) {
		t.Fatalf("IndexGlobs() = %v, want %v", globs, want)
	}
}

// The folder holding .cfmleditor.json maps under its own name, whether or not
// workspacePaths lists it, and a mapping the config wrote for that name wins.
func TestMappingsImplyTheConfigFolder(t *testing.T) {
	root := filepath.Join(t.TempDir(), "myapp")

	writeConfig(t, root, `{"workspaceName":"c","workspacePaths":["../other"],"mappings":{"lib":"./lib"}}`)

	cfg, err := FindConfig(root)
	if err != nil || cfg == nil {
		t.Fatalf("FindConfig: %v, %v", cfg, err)
	}

	got := cfg.Resolved().Mappings
	if got["myapp"] != root {
		t.Errorf("myapp = %q, want %q", got["myapp"], root)
	}

	if got["lib"] != filepath.Join(root, "lib") {
		t.Errorf("explicit mapping lost: lib = %q", got["lib"])
	}

	explicit := filepath.Join(t.TempDir(), "MyApp")

	writeConfig(t, explicit, `{"workspaceName":"c","mappings":{"myapp":"./elsewhere"}}`)

	cfg, err = FindConfig(explicit)
	if err != nil || cfg == nil {
		t.Fatalf("FindConfig: %v, %v", cfg, err)
	}

	m := cfg.Resolved().Mappings
	if len(m) != 1 || m["myapp"] != filepath.Join(explicit, "elsewhere") {
		t.Errorf("an explicit mapping of the folder's name must win, got %v", m)
	}
}

// TestFindConfigReadsAByteOrderMark: Windows editors save one, encoding/json
// refuses it, and the whole config was passed over without a word.
func TestFindConfigReadsAByteOrderMark(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "\ufeff"+`{"workspaceName":"marked"}`)

	cfg, err := FindConfig(dir)
	if err != nil {
		t.Fatal(err)
	}

	if cfg == nil || cfg.Name != "marked" {
		t.Fatalf("expected marked, got %+v", cfg)
	}

	if cfg.raw() == nil {
		t.Error("the config's settings were not read")
	}
}
