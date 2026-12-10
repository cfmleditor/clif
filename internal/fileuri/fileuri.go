// Package fileuri converts between filesystem paths and file:// document URIs.
//
// It is the one place either conversion is written, below every package that
// needs one: internal/parser records a file's own path from its URI and cannot
// import internal/path (which imports the parser), so the conversion lives
// here and internal/path's ToURI and FromURI delegate to it.
//
// A hand-built "file://" + path, or strings.TrimPrefix(u, "file://"), gives the
// right answer for a plain POSIX path and the wrong one on Windows, where the
// two spellings of one file (file:///c%3A/x/A.cfc from uri.File, file://C:\x\A.cfc
// by hand) never meet, and trimming the first gives /c%3A/x/A.cfc, which names
// nothing. Every conversion goes through these functions instead.
package fileuri

import (
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"go.lsp.dev/uri"
)

// Scheme is the only scheme this codebase maps onto the filesystem.
const Scheme = "file://"

// From converts a document URI into a filesystem path for the host platform;
// see [FromFor].
func From(rawURI string) string {
	if !strings.HasPrefix(rawURI, Scheme) {
		return rawURI
	}

	rawURI = driveInPath(rawURI)

	if p := uri.URI(rawURI).FsPath(); p != "" {
		return upperDrive(p)
	}

	return upperDrive(strings.TrimPrefix(rawURI, Scheme))
}

// FromFor converts a document URI into a filesystem path for platform,
// tolerating both the canonical form and the raw form some clients send.
//
// The escapes have to be decoded, but decoding alone is not enough either: a
// client that sends the raw `file://C:\Users\q\App.cfc` parses as a URI whose
// *authority* is the whole path and whose path is empty, so asking the URI for
// its filesystem path returns "". Those clients exist, so the trim is kept as
// the fallback for exactly that case rather than the primary route.
//
// Anything that is not a file URI is returned unchanged: a bare path stays a
// bare path, and an untitled: document keeps its scheme instead of being
// mangled into a path that does not exist.
func FromFor(platform uri.Platform, rawURI string) string {
	if !strings.HasPrefix(rawURI, Scheme) {
		return rawURI
	}

	rawURI = driveInPath(rawURI)

	if p := uri.FsPathFor(uri.URI(rawURI), platform, false); p != "" {
		return upperDrive(p)
	}

	return upperDrive(strings.TrimPrefix(rawURI, Scheme))
}

// upperDrive spells a Windows drive letter in upper case. uri.File writes it
// lower (file:///c%3A/…), so the path read back was c:\x\A.cfc, while
// filepath.Abs, a directory walk and every path a user types give C:\x\A.cfc:
// the same file under two strings, and every map keyed by path or comparison
// of two paths saw two files. A POSIX path never starts with a drive.
func upperDrive(p string) string {
	if len(p) >= 2 && p[1] == ':' && 'a' <= p[0] && p[0] <= 'z' && (len(p) == 2 || p[2] == '\\' || p[2] == '/') {
		return string(p[0]-'a'+'A') + p[1:]
	}

	return p
}

// To converts a filesystem path into a document URI for the host platform.
func To(path string) uri.URI {
	return uri.File(path)
}

// ToFor is [To] for an explicitly chosen platform rather than the host's.
func ToFor(platform uri.Platform, path string) uri.URI {
	return uri.FileFor(platform, path)
}

// driveInPath moves a drive letter out of a file URI's authority:
// file://C:/x.cfm is file:///C:/x.cfm. IntelliJ's VirtualFile.getUrl()
// spells a Windows file that way, and parsed as written the C: is a host, so
// the path came out as the UNC \\C:\x.cfm, which names nothing; clif.format
// then did nothing on Windows (intellilucee#13). A drive letter cannot be a
// host name, so nothing else is read differently.
func driveInPath(rawURI string) string {
	rest := rawURI[len(Scheme):]
	// Only the forward-slash spelling: file://C:\x.cfm already reads as the
	// path through the fallback.
	if len(rest) >= 3 && rest[1] == ':' && rest[2] == '/' && lex.IsASCIILetter(rest[0]) {
		return Scheme + "/" + rest
	}

	return rawURI
}

// Path is the filesystem path a document URI names: [From] for a uri.URI.
// Use it, never u.Path(), which is the URI's path component, percent-decoded:
// on Windows /c:/Users/q/A.cfc, which no file API reads as a path.
func Path(u uri.URI) string {
	return From(string(u))
}
