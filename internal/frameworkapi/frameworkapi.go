// Package frameworkapi serves the API of the frameworks the presets name
// when their source is not in the workspace.
//
// A preset types `event` as coldbox.system.web.context.RequestContext, and
// with ColdBox checked out that is a real file: calls on it are checked,
// completion lists its methods and hover shows them. Without it, every call
// on it was accepted as dynamic and the editor knew nothing about it. The
// stubs here are that API, generated from each framework's own source
// (cmd/cfstubgen) — every method's signature and doc comment, with empty
// bodies — and served to the resolver from a virtual directory, Root, only
// when nothing on disk answers the dot-path. So the editor completes, checks
// and documents a framework it cannot see, and a workspace with the framework
// checked out resolves to the real files exactly as before.
//
// A stub is not something to jump to: IsStub is how go-to-definition and the
// other location answers leave them out.
package frameworkapi

import (
	"embed"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/vfs"
)

//go:embed all:stubs
var stubs embed.FS

// Root is the virtual directory the stubs are served from. Nothing on disk
// lives there; Wrap intercepts every path beneath it.
var Root = func() string {
	if runtime.GOOS == "windows" {
		return `C:\__cfmleditor_frameworks__`
	}

	return "/__cfmleditor_frameworks__"
}()

func init() {
	// Resolution relative to a stub — a bare-word base or return type beside
	// it — goes through the path package's filesystem, not a resolver's.
	cfpath.DefaultFS = Wrap(cfpath.DefaultFS)
}

// index maps each framework to its stubs, keyed by the lowercased path under
// stubs/<framework>/, since a dot-path's case need not match the file's.
var index = sync.OnceValue(func() map[string]map[string]string {
	out := map[string]map[string]string{}

	_ = fs.WalkDir(stubs, "stubs", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".cfc") {
			return err
		}

		fw, rel, ok := strings.Cut(strings.TrimPrefix(p, "stubs/"), "/")
		if !ok {
			return nil
		}

		if out[fw] == nil {
			out[fw] = map[string]string{}
		}

		out[fw][strings.ToLower(rel)] = rel

		return nil
	})

	return out
})

// Set is the stubs for the frameworks one configuration names.
type Set struct {
	frameworks []string
}

// For is the stubs for the named frameworks, or nil when none of them has
// any — so a resolver without presets pays nothing.
func For(frameworks []string) *Set {
	var names []string

	for _, f := range frameworks {
		for _, f := range append([]string{strings.ToLower(f)}, implied[strings.ToLower(f)]...) {
			if _, ok := index()[f]; ok && !slices.Contains(names, f) {
				names = append(names, f)
			}
		}
	}

	if len(names) == 0 {
		return nil
	}

	return &Set{frameworks: names}
}

// Path is the stub for a component dot-path, or "" when none of the set's
// frameworks has one.
func (s *Set) Path(dotted string) string {
	if s == nil || dotted == "" || strings.ContainsAny(dotted, "/\\#$ ") {
		return ""
	}

	key := strings.ToLower(strings.ReplaceAll(dotted, ".", "/")) + ".cfc"

	for _, fw := range s.frameworks {
		if rel, ok := index()[fw][key]; ok {
			return filepath.Join(Root, fw, filepath.FromSlash(rel))
		}
	}

	return ""
}

// Components lists the dot-paths of the components the set's stubs stand for,
// in order. The stubs of the helper templates (HelperPaths) are no
// component's, nor are Playwright's, whose classes are Java.
func (s *Set) Components() []string {
	if s == nil {
		return nil
	}

	var out []string

	for _, fw := range s.frameworks {
		if fw == "playwright" {
			continue
		}

		for key, rel := range index()[fw] {
			if !strings.Contains(key, "/helpers/") {
				out = append(out, strings.ReplaceAll(strings.TrimSuffix(rel, ".cfc"), "/", "."))
			}
		}
	}

	slices.Sort(out)

	return slices.Compact(out)
}

// Packages lists the dot-path packages the set's stubs hold components in.
func (s *Set) Packages() []string {
	if s == nil {
		return nil
	}

	seen := map[string]bool{}

	var out []string

	for _, fw := range s.frameworks {
		for rel := range index()[fw] {
			if i := strings.LastIndexByte(rel, '/'); i > 0 {
				if pkg := strings.ReplaceAll(rel[:i], "/", "."); !seen[pkg] {
					seen[pkg] = true
					out = append(out, pkg)
				}
			}
		}
	}

	slices.Sort(out)

	return out
}

// HelperPaths are the stubs of the helper templates the set's frameworks mix
// into handlers and views (Helpers), which the resolver offers last.
func (s *Set) HelperPaths() []string {
	if s == nil {
		return nil
	}

	var out []string

	for _, fw := range s.frameworks {
		i := slices.IndexFunc(Sources, func(src Source) bool { return src.Framework == fw })
		if i < 0 {
			continue
		}

		for _, h := range Helpers[fw] {
			name := strings.TrimSuffix(path.Base(h.Template), path.Ext(h.Template))
			if rel, ok := index()[fw][strings.ToLower(Sources[i].Prefix)+"/helpers/"+strings.ToLower(name)+".cfc"]; ok {
				out = append(out, filepath.Join(Root, fw, filepath.FromSlash(rel)))
			}
		}
	}

	return out
}

// IDPackages lists the packages the set's frameworks map by file name, in
// which a bare WireBox id is looked for (idPackages).
func (s *Set) IDPackages() []string {
	if s == nil {
		return nil
	}

	var out []string
	for _, fw := range s.frameworks {
		out = append(out, idPackages[fw]...)
	}

	return out
}

// namespaces are the dot-path prefixes that can only mean one framework,
// with the framework whose stubs hold them. framework.* (FW/1) and wheels.*
// are left to their presets: a project may well have a folder of that name.
var namespaces = []struct{ prefix, framework string }{
	{"bxmodules.bxai.models.", "bxai"},
	{"coldbox.system.", "coldbox"},
	{"docbox.", "docbox"},
	{"javaloader.", "javaloader"},
	{"testbox.system.", "testbox"},
	{"commandbox.system.", "commandbox"},
	{"qb.models.", "cfmigrations"},
	{"contentbox.models.", "contentbox"},
	{"cborm.models.", "cborm"},
	{"cbmessagebox.models.", "cbmessagebox"},
	{"cbfs.models.", "cbfs"},
	{"cbvalidation.models.", "cbvalidation"},
	{"cbsecurity.models.", "cbsecurity"},
	{"cbsecurity.interfaces.", "cbsecurity"},
}

// moduleStubs maps a WireBox module namespace (lowercased) to the bundled stub
// framework and relative models/ prefix inside its stub tree.
var moduleStubs = map[string]struct{ framework, prefix string }{
	"qb":           {"cfmigrations", "qb/models/"},
	"cborm":        {"cborm", "cborm/models/"},
	"cbmessagebox": {"cbmessagebox", "cbmessagebox/models/"},
	"cbfs":         {"cbfs", "cbfs/models/"},
	"cbvalidation": {"cbvalidation", "cbvalidation/models/"},
	"cbsecurity":   {"cbsecurity", "cbsecurity/models/"},
	"contentbox":   {"contentbox", "contentbox/models/"},
}

// ModuleModel returns the bundled stub path for a WireBox `Name@module` id
// when the module is not installed in the workspace, or "" if no unique stub
// matches. Both dotted subpaths (`jwt.JwtService@cbsecurity`) and bare model
// basenames (`QueryBuilder@qb`, `MessageBox@cbmessagebox`) are matched under
// the module's models/ tree.
func ModuleModel(name, module string) string {
	if name == "" || module == "" || strings.ContainsAny(name, "/\\#$ ") {
		return ""
	}

	spec, ok := moduleStubs[strings.ToLower(module)]
	if !ok {
		return ""
	}

	fwStubs := index()[spec.framework]
	if len(fwStubs) == 0 {
		return ""
	}

	exact := spec.prefix + strings.ToLower(strings.ReplaceAll(name, ".", "/")) + ".cfc"
	if rel, ok := fwStubs[exact]; ok {
		return filepath.Join(Root, spec.framework, filepath.FromSlash(rel))
	}

	if strings.Contains(name, ".") {
		return ""
	}

	suffix := "/" + strings.ToLower(name) + ".cfc"

	var match string

	for key, rel := range fwStubs {
		if !strings.HasPrefix(key, spec.prefix) || !strings.HasSuffix(key, suffix) {
			continue
		}

		if match != "" {
			return ""
		}

		match = rel
	}

	if match == "" {
		return ""
	}

	return filepath.Join(Root, spec.framework, filepath.FromSlash(match))
}

const mxunitPrefix = "mxunit."

// Namespaced is the stub for a dot-path in one of namespaces, whatever the
// configuration names, or "". The resolver asks it after the preset's own
// set, and after everything on disk.
func Namespaced(dotted string) string {
	// Standalone WireBox exposes the ColdBox injector under /wirebox.
	if strings.EqualFold(dotted, "wirebox.system.ioc.Injector") {
		dotted = "coldbox.system.ioc.Injector"
	}

	// MXUnit is TestBox's compatibility layer: TestBox documents mapping
	// /mxunit to testbox/system/compat, so mxunit.framework.TestCase is
	// testbox.system.compat.framework.TestCase.
	if len(dotted) > len(mxunitPrefix) && strings.EqualFold(dotted[:len(mxunitPrefix)], mxunitPrefix) {
		dotted = "testbox.system.compat." + dotted[len(mxunitPrefix):]
	}

	for _, n := range namespaces {
		if len(dotted) > len(n.prefix) && strings.EqualFold(dotted[:len(n.prefix)], n.prefix) {
			return (&Set{frameworks: []string{n.framework}}).Path(dotted)
		}
	}

	return ""
}

// JavaStub returns the bundled Java stub path for a fully-qualified Java class
// name (e.g. "java.io.File", "com.lowagie.text.pdf.PdfWriter"), or "" when no
// bundled stub exists.
func JavaStub(class string) string {
	if class == "" || strings.ContainsAny(class, "/\\# ") || !strings.Contains(class, ".") {
		return ""
	}

	key := strings.ToLower(strings.ReplaceAll(class, ".", "/")) + ".cfc"
	if rel, ok := index()["java"][key]; ok {
		return filepath.Join(Root, "java", filepath.FromSlash(rel))
	}

	return ""
}

// JavaClasses lists the Java classes there are stubs of, in order.
var JavaClasses = sync.OnceValue(func() []string {
	out := make([]string, 0, len(index()["java"]))

	for _, rel := range index()["java"] {
		out = append(out, strings.ReplaceAll(strings.TrimSuffix(rel, ".cfc"), "/", "."))
	}

	slices.Sort(out)

	return out
})

// NamespaceOf is the framework whose namespace dotted is in, or "".
func NamespaceOf(dotted string) string {
	for _, n := range namespaces {
		if len(dotted) > len(n.prefix) && strings.EqualFold(dotted[:len(n.prefix)], n.prefix) {
			return n.framework
		}
	}

	return ""
}

// IsStub reports whether a path is one of the stubs.
func IsStub(p string) bool {
	return p == Root || strings.HasPrefix(p, Root+string(filepath.Separator))
}

// IsJavaStub reports whether a path is one of the bundled Java stubs.
func IsJavaStub(p string) bool {
	prefix := filepath.Join(Root, "java") + string(filepath.Separator)

	return strings.HasPrefix(p, prefix)
}

// IsJavaStubURI reports whether a file URI names one of the bundled Java stubs.
func IsJavaStubURI(u string) bool {
	return strings.Contains(u, "__cfmleditor_frameworks__") && IsJavaStub(cfpath.FromURI(u))
}

// IsStubURI reports whether a file URI names one of the stubs.
func IsStubURI(u string) bool {
	return strings.Contains(u, "__cfmleditor_frameworks__") && IsStub(cfpath.FromURI(u))
}

// embedded is the embed path for a path under Root.
func embedded(p string) (string, bool) {
	p = filepath.Clean(p)
	if !IsStub(p) {
		return "", false
	}

	rest := strings.TrimPrefix(strings.TrimPrefix(p, Root), string(filepath.Separator))
	if rest == "" {
		return "stubs", true
	}

	return path.Join("stubs", filepath.ToSlash(rest)), true
}

// StubText is a stub's text, for a path under Root.
func StubText(p string) (string, bool) {
	e, ok := embedded(p)
	if !ok {
		return "", false
	}

	data, err := stubs.ReadFile(e)
	if err != nil {
		return "", false
	}

	return string(data), true
}

// ContentScheme is the URI scheme a stub is named by for an editor that asks
// the server for a document's text (LSP 3.18 workspace/textDocumentContent):
// clif-stub:///coldbox/system/web/context/RequestContext.cfc. A stub's own
// path is under Root, which is on no disk the editor can read.
const ContentScheme = "clif-stub"

// ContentURI is the clif-stub URI of the stub at path p, a path under Root.
func ContentURI(p string) (string, bool) {
	e, ok := embedded(p)
	if !ok || e == "stubs" {
		return "", false
	}

	// No authority, written as VS Code writes such a URI (clif-stub:/a/b) and
	// as go.lsp.dev/uri reads one back, so the URI the editor sends is the
	// one the server gave it.
	u := url.URL{Scheme: ContentScheme, Path: "/" + strings.TrimPrefix(e, "stubs/"), OmitHost: true}

	return u.String(), true
}

// ContentPath is the path under Root that a clif-stub URI names, when it
// names a stub: no URI of another scheme, and none that climbs out of the
// stubs, names one.
func ContentPath(u string) (string, bool) {
	parsed, err := url.Parse(u)
	if err != nil || parsed.Scheme != ContentScheme || parsed.Host != "" {
		return "", false
	}

	rel := strings.TrimPrefix(path.Clean("/"+parsed.Path), "/")
	if rel == "" || rel == "." {
		return "", false
	}

	p := filepath.Join(Root, filepath.FromSlash(rel))
	if _, ok := StubText(p); !ok {
		return "", false
	}

	return p, true
}

// IsContentURI reports whether u is of the clif-stub scheme.
func IsContentURI(u string) bool {
	return strings.HasPrefix(u, ContentScheme+":")
}

// DefaultStubCacheDir returns the per-user cache directory where bundled stubs
// are materialized read-only for editors that do not support LSP 3.18
// workspace/textDocumentContent.
func DefaultStubCacheDir() string {
	dir, err := os.UserCacheDir()
	if err != nil || dir == "" {
		return privateStubDir()
	}

	return filepath.Join(dir, "clif", "stubs")
}

// privateStubDir stands in where the user has no cache directory. A fixed name
// under the shared temporary directory could be prepared by someone else, with
// a link to a file of the user's where a stub would be written, so that name is
// used only while it is a directory of this user's that no one else can open.
// Otherwise one is made for this process. It is checked each time it is asked
// for, as a temporary directory may be cleared under a long-running server.
func privateStubDir() string {
	privateStubs.Lock()
	defer privateStubs.Unlock()

	if privateStubs.dir == "" || !ownDir(privateStubs.dir) {
		privateStubs.dir = newPrivateStubDir()
	}

	return privateStubs.dir
}

var privateStubs struct {
	sync.Mutex
	dir string
}

func newPrivateStubDir() string {
	dir := filepath.Join(os.TempDir(), "clif-stubs-"+strconv.Itoa(os.Getuid()))
	if err := os.Mkdir(dir, 0o700); (err == nil || errors.Is(err, fs.ErrExist)) && ownDir(dir) {
		return dir
	}

	dir, err := os.MkdirTemp("", "clif-stubs-*")
	if err != nil {
		return ""
	}

	return dir
}

var materializeMu sync.Mutex

// MaterializeStub writes the embedded stub at p (under Root) into cacheRoot as
// a read-only file and returns its disk path, skipping the write when the
// cached file already has the exact same bytes.
func MaterializeStub(p, cacheRoot string) (string, bool) {
	e, ok := embedded(p)
	if !ok || e == "stubs" {
		return "", false
	}

	text, ok := StubText(p)
	if !ok {
		return "", false
	}

	if cacheRoot == "" {
		cacheRoot = DefaultStubCacheDir()
	}

	if cacheRoot == "" {
		return "", false
	}

	rel := strings.TrimPrefix(e, "stubs/")
	dst := filepath.Join(cacheRoot, filepath.FromSlash(rel))

	if ready, stop := stubReady(dst, text); stop {
		if ready {
			return dst, true
		}

		return "", false
	}

	materializeMu.Lock()
	defer materializeMu.Unlock()

	if ready, stop := stubReady(dst, text); stop {
		if ready {
			return dst, true
		}

		return "", false
	}

	if !writeStubAtomic(dst, text) {
		return "", false
	}

	return dst, true
}

// stubReady checks whether dst already holds text as a read-only regular file
// (ready=true, stop=true), or is a non-regular entry such as a pipe that must
// be left alone (ready=false, stop=true).
func stubReady(dst, text string) (ready, stop bool) {
	existing, err := vfs.ReadRegular(dst)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, false
		}

		return false, true
	}

	if string(existing) != text {
		return false, false
	}

	if fi, err := os.Stat(dst); err == nil && fi.Mode().Perm()&0o222 == 0 {
		return true, true
	}

	return os.Chmod(dst, 0o400) == nil, true
}

func writeStubAtomic(dst, text string) bool {
	// Only this user's: the stand-in directory is refused if others can open
	// it, and this may be what creates it again.
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false
	}

	tmp, err := os.CreateTemp(dir, filepath.Base(dst)+".*.tmp")
	if err != nil {
		return false
	}

	tmpPath := tmp.Name()
	cleanup := true

	defer func() {
		if cleanup {
			_ = os.Chmod(tmpPath, 0o600)
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.WriteString(text); err != nil {
		_ = tmp.Close()

		return false
	}

	if err := tmp.Close(); err != nil {
		return false
	}

	// Use os.Chmod by path after closing: (*os.File).Chmod returns EWINDOWS on Windows.
	if err := os.Chmod(tmpPath, 0o400); err != nil {
		return false
	}

	if err := os.Rename(tmpPath, dst); err != nil {
		// On Windows, replacing a read-only destination requires making it writable first.
		_ = os.Chmod(dst, 0o600)

		if err := os.Rename(tmpPath, dst); err != nil {
			// Another process may have materialized the same bytes concurrently.
			if cur, rerr := vfs.ReadRegular(dst); rerr == nil && string(cur) == text {
				return true
			}

			return false
		}
	}

	cleanup = false

	return true
}
