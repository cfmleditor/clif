package lint

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/cfmleditor/clif/internal/cflint"
	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/vfs"
)

// AttachResolver attaches a workspace Resolver to eng when eng supports
// cross-file workspace lint rules (NativeRunner or HybridRunner).
func AttachResolver(eng Engine, r *resolve.Resolver) {
	if r == nil {
		return
	}

	switch e := eng.(type) {
	case *NativeRunner:
		e.SetResolver(r)
	case *HybridRunner:
		if e.native != nil {
			e.native.SetResolver(r)
		}
	}
}

// AttachResolverSource is AttachResolver for a resolver that is replaced while
// eng is in use (NativeRunner.SetResolverSource).
func AttachResolverSource(eng Engine, source func() *resolve.Resolver) {
	switch e := eng.(type) {
	case *NativeRunner:
		e.SetResolverSource(source)
	case *HybridRunner:
		if e.native != nil {
			e.native.SetResolverSource(source)
		}
	}
}

// AttachUnresolvedChecker gives eng's native runner the rule UNRESOLVED's
// check (NativeRunner.SetUnresolvedChecker), when eng has one.
func AttachUnresolvedChecker(eng Engine, c UnresolvedChecker) {
	if c == nil {
		return
	}

	switch e := eng.(type) {
	case *NativeRunner:
		e.SetUnresolvedChecker(c)
	case *HybridRunner:
		if e.native != nil {
			e.native.SetUnresolvedChecker(c)
		}
	}
}

// AttachRuleOverrides applies per-rule overrides (from .clif.json linting.rules)
// to eng when eng supports them (NativeRunner or HybridRunner).
func AttachRuleOverrides(eng Engine, overrides map[string]string) {
	if len(overrides) == 0 {
		return
	}

	switch e := eng.(type) {
	case *NativeRunner:
		e.SetRuleOverrides(overrides)
	case *HybridRunner:
		if e.native != nil {
			e.native.SetRuleOverrides(overrides)
		}
	}
}

// AttachAudit puts eng's native runner in audit mode (NativeRunner.SetAudit).
// It reports false when eng has no native runner to audit with.
func AttachAudit(eng Engine, codes []string, noSuppress bool) bool {
	switch e := eng.(type) {
	case *NativeRunner:
		e.SetAudit(codes, noSuppress)

		return true
	case *HybridRunner:
		if e.native != nil {
			e.native.SetAudit(codes, noSuppress)

			return true
		}
	}

	return false
}

// AttachConfigOverrides applies .clif.json linting.* overrides (includes, rules,
// parameters, excludeFiles) to eng when eng supports them.
func AttachConfigOverrides(eng Engine, overrides ConfigOverrides) {
	if overrides.Empty() {
		return
	}

	switch e := eng.(type) {
	case *NativeRunner:
		e.SetConfigOverrides(overrides)
	case *HybridRunner:
		if e.native != nil {
			e.native.SetConfigOverrides(overrides)
		}
	}
}

// AttachCFMLEngine tells eng's native rules which CFML engine the project
// runs on: .clif.json's cfmlEngine, in any case ("" or an unknown value
// leaves it unset).
func AttachCFMLEngine(eng Engine, engine string) {
	name, ok := config.NormalizeCFMLEngine(engine)
	if !ok {
		return
	}

	switch e := eng.(type) {
	case *NativeRunner:
		e.SetCFMLEngine(name)
	case *HybridRunner:
		if e.native != nil {
			e.native.SetCFMLEngine(name)
		}
	}
}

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
func WorkspaceResolver(r *config.Resolved, folders []string) *resolve.Resolver {
	var res *resolve.Resolver

	if r == nil {
		res = &resolve.Resolver{FS: vfs.OS{}, Index: index.New(), WorkspaceFolders: folders}
	} else {
		s := resolve.SettingsFromConfig(r, folders)
		res = resolve.NewBatchResolver(vfs.OS{}, index.New(), &s)
	}

	IndexIncludes(res, folders)

	return res
}

// IndexIncludes records each CFML file's includes under folders in the
// resolver's index, so a rule can ask which templates include a file
// (IMPLICIT_SCOPE reads the names they set). Only the include lists are
// recorded: a byte scan, not a parse, of each file.
func IndexIncludes(res *resolve.Resolver, folders []string) {
	files := cfpath.CollectCFML(res.FS, folders)

	var (
		wg   sync.WaitGroup
		next atomic.Int64
	)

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
					if incs := parser.ExtractIncludes(string(content)); len(incs) > 0 {
						res.Index.SetIncludes(cfpath.ToURI(files[i]), incs)
					}
				})
			}
		})
	}

	wg.Wait()
}

// NewEngine constructs the requested lint Engine ("native", "hybrid", or
// "cflint"). Empty engineName defaults to "native"; any other name is an
// error, so a misspelt linting.engine never quietly runs the CFLint subprocess.
func NewEngine(ctx context.Context, engineName, minSeverity, version string) (Engine, error) {
	name, ok := config.NormalizeLintEngine(engineName)
	if !ok {
		return nil, fmt.Errorf("unknown lint engine %q: want one of native, hybrid, cflint", engineName)
	}

	switch name {
	case config.LintEngineHybrid:
		native := NewNativeRunner(DefaultRegistry, minSeverity, version)

		// When CFLint is unavailable in hybrid mode, still allow native rules
		// (which covers 100% of a native-only .cflintrc). The fallback stays
		// a nil interface then: a typed nil *cflint.Runner stored in it would
		// pass HybridRunner's nil check and panic on first use.
		var fb Engine
		if r, err := cflint.NewRunner(ctx, minSeverity); err == nil {
			fb = r
		}

		return NewHybridRunner(native, fb), nil
	case config.LintEngineCFLint:
		return cflint.NewRunner(ctx, minSeverity)
	default:
		return NewNativeRunner(DefaultRegistry, minSeverity, version), nil
	}
}
