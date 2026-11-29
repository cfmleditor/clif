package lint

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// IncludesShadow is a .cflintrc whose includes list a .clif.json
// linting.includes replaces, and how the two lists differ.
//
// A non-empty linting.includes replaces every .cflintrc's list for clif, while
// CFLint (a CI job, a pre-commit hook) goes on reading the .cflintrc alone. When
// the two differ, clif and CFLint report different rules for the same files and
// nothing says why: clif's results simply stop matching the build's.
type IncludesShadow struct {
	Config   string   // the clif config file whose linting.includes applies; "" when the editor sent it
	CFLintRC string   // the nearest .cflintrc listing includes
	Added    []string // rules clif runs there that the .cflintrc leaves out
	Dropped  []string // rules the .cflintrc runs that clif leaves out
}

// String describes the difference in one line.
func (s IncludesShadow) String() string {
	var parts []string

	if len(s.Added) > 0 {
		parts = append(parts, fmt.Sprintf("adds %d rule(s) it leaves out (%s)", len(s.Added), abbreviate(s.Added)))
	}

	if len(s.Dropped) > 0 {
		parts = append(parts, fmt.Sprintf("drops %d rule(s) it lists (%s)", len(s.Dropped), abbreviate(s.Dropped)))
	}

	source := "linting.includes from the editor's settings"
	if s.Config != "" {
		source = "linting.includes in " + s.Config
	}

	return fmt.Sprintf("%s replaces the includes in %s: it %s. CFLint, which reads only .cflintrc, reports differently; "+
		"remove linting.includes to lint by each .cflintrc, or make the lists match", source, s.CFLintRC, strings.Join(parts, " and "))
}

func abbreviate(codes []string) string {
	const shown = 4
	if len(codes) <= shown {
		return strings.Join(codes, ", ")
	}

	return strings.Join(codes[:shown], ", ") + fmt.Sprintf(", +%d more", len(codes)-shown)
}

// ShadowedIncludes reports each .cflintrc governing files whose includes list
// differs from includes (the linting.includes of configFile, a .clif.json or
// its legacy name; "" when the editor sent it), once per .cflintrc,
// sorted by path. It reports nothing when includes is empty, since then each
// .cflintrc's own list applies. A .cflintrc that cannot be read is skipped:
// linting reports that error itself.
func ShadowedIncludes(files, includes []string, configFile string) []*IncludesShadow {
	want := codeSet(includes)
	if len(want) == 0 {
		return nil
	}

	seenDir := make(map[string]bool)
	seenRC := make(map[string]bool)

	var out []*IncludesShadow

	for _, f := range files {
		abs, err := filepath.Abs(f)
		if err != nil {
			continue
		}

		dir := filepath.Dir(abs)
		if seenDir[dir] {
			continue
		}

		seenDir[dir] = true

		rc, err := LoadRCForDir(dir)
		if err != nil || !rc.HasIncludes || rc.IncludesFrom == "" || seenRC[rc.IncludesFrom] {
			continue
		}

		seenRC[rc.IncludesFrom] = true

		have := make(map[string]bool, len(rc.Includes))

		for code := range rc.Includes {
			if !rc.Excludes[code] {
				have[code] = true
			}
		}

		sh := &IncludesShadow{Config: configFile, CFLintRC: rc.IncludesFrom, Added: missingFrom(want, have), Dropped: missingFrom(have, want)}
		if len(sh.Added) > 0 || len(sh.Dropped) > 0 {
			out = append(out, sh)
		}
	}

	slices.SortFunc(out, func(a, b *IncludesShadow) int { return strings.Compare(a.CFLintRC, b.CFLintRC) })

	return out
}

func codeSet(codes []string) map[string]bool {
	out := make(map[string]bool, len(codes))

	for _, c := range codes {
		if c = strings.ToUpper(strings.TrimSpace(c)); c != "" {
			out[c] = true
		}
	}

	return out
}

// missingFrom returns the codes in a that b lacks, sorted.
func missingFrom(a, b map[string]bool) []string {
	var out []string

	for c := range a {
		if !b[c] {
			out = append(out, c)
		}
	}

	slices.Sort(out)

	return out
}
