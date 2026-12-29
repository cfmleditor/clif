package unresolved

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/vfs"
)

// The candidates of a finding are looked up with the settings of the project its
// file is in, as the finding was: a mapping of its own was not known.
func TestCandidatesUseTheFilesOwnResolver(t *testing.T) {
	dir := t.TempDir()

	var paths []string

	for name, src := range map[string]string{
		"two/one/Thing.cfc":     `component {}`,
		"two/another/Thing.cfc": `component {}`,
		"two/page.cfm":          "<cfscript>\nimport a.*;\nimport b.*;\nx = new Thing();\nx.go();\n</cfscript>",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}

		paths = append(paths, p)
	}

	page := filepath.Join(dir, "two", "page.cfm")
	mapped := &Options{WorkspaceFolders: []string{dir}}
	mapped.Mappings = map[string]string{"a": filepath.Join(dir, "two", "one"), "b": filepath.Join(dir, "two", "another")}
	own := NewResolver(vfs.OS{}, paths, mapped)

	rep := Scan(vfs.OS{}, paths, []string{page}, &Options{
		WorkspaceFolders: []string{dir}, Candidates: true,
		ResolverFor: func(*resolve.Resolver, string) *resolve.Resolver { return own },
	})

	for i := range rep.Calls {
		if c := &rep.Calls[i]; c.CandidateCount == 2 {
			return
		}
	}

	t.Errorf("no finding offers both classes: %+v", rep.Calls)
}
