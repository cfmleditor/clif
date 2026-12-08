package lint

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/cfmleditor/clif/internal/cflint"
	"github.com/cfmleditor/clif/internal/vfs"
)

// rcEntry represents one entry in a .cflintrc "includes" or "excludes" array.
type rcEntry struct {
	Code     string `json:"code"`
	Severity string `json:"severity,omitempty"`
}

// rcParam represents one `{name, value}` entry in a `.cflintrc` rule's parameter list.
type rcParam struct {
	Name  string `json:"name"`
	Value any    `json:"value"`
}

// rcRule represents one entry in a `.cflintrc` "rule" array.
type rcRule struct {
	Name      string    `json:"name"`
	ClassName string    `json:"className"`
	Parameter []rcParam `json:"parameter"`
}

// rcFile is the on-disk JSON schema of a .cflintrc file.
type rcFile struct {
	Rule          []rcRule       `json:"rule"`
	Includes      []rcEntry      `json:"includes"`
	Excludes      []rcEntry      `json:"excludes"`
	InheritParent *bool          `json:"inheritParent"`
	Parameters    map[string]any `json:"parameters"`
	ExcludeFiles  []string       `json:"excludeFiles"`
}

// RCConfig is the effective .cflintrc rule configuration for a directory after
// walking upward and merging parent configs (stopping at inheritParent: false).
type RCConfig struct {
	// HasIncludes is true when at least one config in the chain specified a
	// non-empty "includes" list (meaning only listed rules are active).
	HasIncludes bool
	// Includes maps uppercased rule code -> optional severity override ("" for default).
	Includes map[string]string
	// Excludes holds uppercased rule codes explicitly disabled.
	Excludes map[string]bool
	// Parameters holds merged rule parameters (child overrides parent).
	Parameters map[string]any
	// ExcludeFiles holds compiled excludeFiles regexes.
	ExcludeFiles []*regexp.Regexp
	// IncludesFrom is the nearest .cflintrc in the chain that lists includes,
	// "" when none does.
	IncludesFrom string
	// Enabled holds the uppercased rule codes .clif.json's linting.rules turns
	// on by name (on, true, enabled, or a severity): the only switch that runs
	// an Experimental rule.
	Enabled map[string]bool
}

// LoadRC resolves the effective .cflintrc for filePath by walking upward from
// filepath.Dir(filePath) until a config sets "inheritParent": false or the
// filesystem root is reached.
func LoadRC(filePath string) (*RCConfig, error) {
	abs, err := filepath.Abs(filePath)
	if err != nil {
		return nil, err
	}

	return LoadRCForDir(filepath.Dir(abs))
}

// rcChain reads the .cflintrc files that apply to dir, nearest first, up to
// one that sets "inheritParent": false, and the nearest one listing includes.
func rcChain(dir string) (chain []rcFile, includesFrom string, err error) {
	for cur := dir; ; {
		path := filepath.Join(cur, cflint.ConfigFile)

		rc, found, err := readRCFile(path)
		if err != nil {
			return nil, "", err
		}

		if found {
			if includesFrom == "" && len(rc.Includes) > 0 {
				includesFrom = path
			}

			chain = append(chain, rc)
			if rc.InheritParent != nil && !*rc.InheritParent {
				break
			}
		}

		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}

		cur = parent
	}

	return chain, includesFrom, nil
}

// LoadRCForDir resolves the effective .cflintrc for dir.
func LoadRCForDir(dir string) (*RCConfig, error) {
	chain, includesFrom, err := rcChain(dir)
	if err != nil {
		return nil, err
	}

	cfg := &RCConfig{
		Includes:     make(map[string]string),
		Excludes:     make(map[string]bool),
		Parameters:   make(map[string]any),
		IncludesFrom: includesFrom,
	}

	// Merge parent -> child so child entries override parent entries.
	for i := range slices.Backward(chain) {
		rc := &chain[i]
		if len(rc.Includes) > 0 {
			cfg.HasIncludes = true

			for _, inc := range rc.Includes {
				code := strings.ToUpper(strings.TrimSpace(inc.Code))
				if code == "" {
					continue
				}

				cfg.Includes[code] = strings.ToUpper(strings.TrimSpace(inc.Severity))
				delete(cfg.Excludes, code)
			}
		}

		for _, exc := range rc.Excludes {
			code := strings.ToUpper(strings.TrimSpace(exc.Code))
			if code == "" {
				continue
			}

			cfg.Excludes[code] = true
		}

		maps.Copy(cfg.Parameters, rc.Parameters)

		for _, r := range rc.Rule {
			ruleKey := strings.TrimSpace(r.Name)
			if ruleKey == "" {
				ruleKey = strings.TrimSpace(r.ClassName)
			}

			if ruleKey == "" {
				continue
			}

			for _, p := range r.Parameter {
				pName := strings.TrimSpace(p.Name)
				if pName != "" {
					cfg.Parameters[ruleKey+"."+pName] = p.Value
				}
			}
		}

		for _, pat := range rc.ExcludeFiles {
			if strings.TrimSpace(pat) == "" {
				continue
			}

			re, err := regexp.Compile(pat)
			if err != nil {
				return nil, fmt.Errorf(".cflintrc invalid excludeFiles regex %q: %w", pat, err)
			}

			cfg.ExcludeFiles = append(cfg.ExcludeFiles, re)
		}
	}

	return cfg, nil
}

func readRCFile(path string) (rcFile, bool, error) {
	data, err := vfs.ReadRegular(path)
	if errors.Is(err, os.ErrNotExist) {
		return rcFile{}, false, nil
	}

	if err != nil {
		return rcFile{}, false, fmt.Errorf("%s: %w", path, err)
	}

	// Strip optional UTF-8 BOM, matching cflint.CheckConfigs.
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))

	var rc rcFile
	if err := json.Unmarshal(data, &rc); err != nil {
		return rcFile{}, false, fmt.Errorf("%s is not valid JSON (%w)", path, err)
	}

	return rc, true, nil
}

// RuleEnabled reports whether rule code is enabled by this .cflintrc.
func (c *RCConfig) RuleEnabled(code string) bool {
	if c == nil {
		return true
	}

	k := strings.ToUpper(strings.TrimSpace(code))
	if c.Excludes[k] {
		return false
	}

	if c.HasIncludes {
		_, ok := c.Includes[k]

		return ok
	}

	return true
}

// RuleEnabledByName reports whether .clif.json's linting.rules turns rule
// code on by name, which an Experimental rule needs before it runs.
func (c *RCConfig) RuleEnabledByName(code string) bool {
	return c != nil && c.Enabled[strings.ToUpper(strings.TrimSpace(code))]
}

// RuleOptedIn reports whether the config names rule code, as an OptIn rule
// needs before it runs: an includes list holds it (linting.rules turning it
// on adds it there) and nothing excludes it. A nil config names nothing.
func (c *RCConfig) RuleOptedIn(code string) bool {
	if c == nil {
		return false
	}

	k := strings.ToUpper(strings.TrimSpace(code))
	if c.Excludes[k] {
		return false
	}

	_, included := c.Includes[k]

	return included || c.Enabled[k]
}

// RuleSeverity returns the configured severity override for code, or
// defaultSev when none is specified.
func (c *RCConfig) RuleSeverity(code, defaultSev string) string {
	if c != nil {
		if sev := c.Includes[strings.ToUpper(strings.TrimSpace(code))]; sev != "" {
			return sev
		}
	}

	return defaultSev
}

// ParamString returns a string parameter value (or "" if absent or non-string).
func (c *RCConfig) ParamString(key string) string {
	if c == nil {
		return ""
	}

	v, ok := c.Parameters[key]
	if !ok {
		return ""
	}

	s, _ := v.(string)

	return s
}

// ParamList returns a list parameter: a JSON array of strings, or a string
// of entries separated by commas or whitespace. nil when absent.
func (c *RCConfig) ParamList(key string) []string {
	if c == nil {
		return nil
	}

	switch v := c.Parameters[key].(type) {
	case string:
		return strings.FieldsFunc(v, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
	case []any:
		out := make([]string, 0, len(v))

		for _, e := range v {
			if s, ok := e.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}

		return out
	case []string:
		return v
	}

	return nil
}

// FileExcluded reports whether filePath matches any excludeFiles pattern.
func (c *RCConfig) FileExcluded(filePath string) bool {
	if c == nil || len(c.ExcludeFiles) == 0 {
		return false
	}

	slashed := filepath.ToSlash(filePath)
	for _, re := range c.ExcludeFiles {
		if re.MatchString(filePath) || re.MatchString(slashed) {
			return true
		}
	}

	return false
}

// ConfigOverrides holds native lint configuration from .clif.json linting.*
// layered on top of (or replacing) .cflintrc so projects can retire .cflintrc.
type ConfigOverrides struct {
	Includes     []string
	Rules        map[string]string
	Parameters   map[string]any
	ExcludeFiles []string
}

// Empty reports whether no override fields are set.
func (o ConfigOverrides) Empty() bool {
	return len(o.Includes) == 0 && len(o.Rules) == 0 && len(o.Parameters) == 0 && len(o.ExcludeFiles) == 0
}

// ApplyConfigOverrides returns a cloned RCConfig with .clif.json linting.*
// overrides applied on top. When o.Includes is non-empty, it replaces any
// .cflintrc includes allowlist; o.Rules then enables/disables or overrides
// severities; o.Parameters merges on top of .cflintrc parameters; and
// o.ExcludeFiles appends compiled file-exclusion regexes.
func (c *RCConfig) ApplyConfigOverrides(o ConfigOverrides) (*RCConfig, error) {
	if o.Empty() {
		return c, nil
	}

	out := &RCConfig{
		HasIncludes: c != nil && c.HasIncludes,
		Includes:    make(map[string]string),
		Excludes:    make(map[string]bool),
		Parameters:  make(map[string]any),
		Enabled:     make(map[string]bool),
	}

	if c != nil {
		maps.Copy(out.Includes, c.Includes)
		maps.Copy(out.Excludes, c.Excludes)
		maps.Copy(out.Enabled, c.Enabled)
		maps.Copy(out.Parameters, c.Parameters)

		if len(c.ExcludeFiles) > 0 {
			out.ExcludeFiles = append(out.ExcludeFiles, c.ExcludeFiles...)
		}
	}

	if len(o.Includes) > 0 {
		out.HasIncludes = true
		out.Includes = make(map[string]string, len(o.Includes))

		for _, raw := range o.Includes {
			code := strings.ToUpper(strings.TrimSpace(raw))
			if code == "" {
				continue
			}

			delete(out.Excludes, code)
			out.Includes[code] = ""
		}
	}

	for rawCode, rawVal := range o.Rules {
		code := strings.ToUpper(strings.TrimSpace(rawCode))
		val := strings.ToLower(strings.TrimSpace(rawVal))

		if code == "" || val == "" {
			continue
		}

		switch val {
		case "off", "false", "disabled", "none":
			out.Excludes[code] = true
			delete(out.Includes, code)
			delete(out.Enabled, code)
		case "on", "true", "enabled":
			delete(out.Excludes, code)
			out.Includes[code] = ""
			out.Enabled[code] = true
		default:
			delete(out.Excludes, code)
			out.Includes[code] = strings.ToUpper(val)
			out.Enabled[code] = true
		}
	}

	maps.Copy(out.Parameters, o.Parameters)

	for _, pat := range o.ExcludeFiles {
		if strings.TrimSpace(pat) == "" {
			continue
		}

		re, err := regexp.Compile(pat)
		if err != nil {
			return nil, fmt.Errorf(".clif.json linting.excludeFiles invalid regex %q: %w", pat, err)
		}

		out.ExcludeFiles = append(out.ExcludeFiles, re)
	}

	return out, nil
}

// ApplyRuleOverrides returns a shallow-cloned RCConfig with .clif.json
// `linting.rules` overrides applied on top. Values of "off"/"false" disable
// the rule; "on"/"true" enable it with its default severity; any other value
// enables the rule with that uppercased severity.
func (c *RCConfig) ApplyRuleOverrides(overrides map[string]string) *RCConfig {
	out, _ := c.ApplyConfigOverrides(ConfigOverrides{Rules: overrides})

	return out
}
