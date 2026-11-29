package lint

import (
	"context"
	"fmt"

	"github.com/cfmleditor/clif/internal/cflint"
	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/resolve"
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
