package lint

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/vfs"
)

// ConfigOverridesFromResolved builds a ConfigOverrides from a resolved .clif.json.
func ConfigOverridesFromResolved(r *config.Resolved) ConfigOverrides {
	if r == nil {
		return ConfigOverrides{}
	}

	return ConfigOverrides{
		Includes:     r.LintIncludes,
		Rules:        r.LintRules,
		Parameters:   r.LintParameters,
		ExcludeFiles: r.LintExcludeFiles,
	}
}

// WorkspaceResolver is the resolver the command-line lint entrypoints give
// the native rules: built from the whole resolved config (componentResolvers,
// frameworks, beans, ...) as `clif explain` and `clif unresolved` build theirs,
// so a rule asking what a variable holds gets the answer those commands give.
// With no config it knows only the workspace folders.
//
// folders are where a component is looked up, and includes the directories
// whose files are read for the templates they include (IndexIncludes).
func WorkspaceResolver(r *config.Resolved, folders, includes []string) *resolve.Resolver {
	var res *resolve.Resolver

	if r == nil {
		res = &resolve.Resolver{FS: vfs.OS{}, Index: index.New(), WorkspaceFolders: folders}
	} else {
		s := resolve.SettingsFromConfig(r, folders)
		res = resolve.NewBatchResolver(vfs.OS{}, index.New(), &s)
	}

	IndexIncludes(res, includes)

	return res
}

// IndexIncludes records each CFML file's includes under folders in the
// resolver's index, so a rule can ask which templates include a file
// (IMPLICIT_SCOPE reads the names they set), and notes the name each component
// extends, for UNUSED_PRIVATE_METHOD to find a base's subclasses. Both are a
// byte scan, not a parse, of each file.
func IndexIncludes(res *resolve.Resolver, folders []string) {
	IndexIncludesFiles(res, cfpath.CollectCFML(res.FS, folders))
}

// IndexIncludesFiles records each listed file's includes in the resolver's
// index without re-walking the filesystem.
func IndexIncludesFiles(res *resolve.Resolver, files []string) {
	var (
		wg   sync.WaitGroup
		next atomic.Int64
	)

	extenders := extendersOf(res)

	for range runtime.GOMAXPROCS(0) {
		wg.Go(func() {
			for {
				i := int(next.Add(1)) - 1
				if i >= len(files) {
					return
				}

				content, err := res.FS.ReadFile(files[i])
				if err != nil {
					continue
				}

				recovering("include scan panic", files[i], func() {
					text := string(content)
					if incs := parser.ExtractIncludes(text); len(incs) > 0 {
						res.Index.SetIncludes(cfpath.ToURI(files[i]), incs)
					}

					if cfpath.IsCFCFile(files[i]) {
						extenders.add(files[i], text)
					}
				})
			}
		})
	}

	wg.Wait()
}

// NewEngine is the runner linting.engine names: native, which "" and the names
// of the removed CFLint engines mean too (config.LintEngineRemoved warns of
// those). Any other name is an error, so a misspelt one never passes unseen.
func NewEngine(engineName, minSeverity, version string) (*NativeRunner, error) {
	if _, ok := config.NormalizeLintEngine(engineName); !ok {
		return nil, fmt.Errorf("unknown lint engine %q: the only one is %s", engineName, config.LintEngineNative)
	}

	return NewNativeRunner(DefaultRegistry, minSeverity, version), nil
}
