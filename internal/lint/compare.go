package lint

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cfmleditor/clif/internal/lint/report"
)

// FindingKey uniquely identifies a finding for parity comparison between two
// lint engines: normalized file path, 1-based line, and uppercased rule code.
type FindingKey struct {
	File string
	Line int
	Rule string
}

// Comparison summarizes the rule-by-rule parity between a native run and a
// CFLint baseline run.
type Comparison struct {
	Matched int
	// MatchedOtherLine counts findings the two engines agree on but place on
	// different lines: same file, rule and variable, left over once the exact
	// matches are taken. CFLint reports some rules at a function's line and the
	// native engine at the argument's, which matching by line alone counted as
	// a finding missed on each side.
	MatchedOtherLine int
	OnlyNative       []report.RunIssue
	OnlyCFLint       []report.RunIssue
}

// CompareRuns diffs native and cflintRun by (file, line, rule) counts so
// corpus parity checks can pinpoint false positives (OnlyNative) and false
// negatives (OnlyCFLint).
func CompareRuns(native, cflintRun *report.Run) Comparison {
	var cmp Comparison

	nativeCounts := make(map[FindingKey]int)
	cflintCounts := make(map[FindingKey]int)

	if native != nil {
		for i := range native.Issues {
			nativeCounts[keyOf(&native.Issues[i])]++
		}
	}

	if cflintRun != nil {
		for i := range cflintRun.Issues {
			cflintCounts[keyOf(&cflintRun.Issues[i])]++
		}
	}

	matched := make(map[FindingKey]int)

	for k, nc := range nativeCounts {
		if cc := cflintCounts[k]; cc > 0 {
			m := min(nc, cc)
			matched[k] = m
			cmp.Matched += m
		}
	}

	if native != nil {
		rem := make(map[FindingKey]int, len(matched))
		maps.Copy(rem, matched)

		for i := range native.Issues {
			k := keyOf(&native.Issues[i])
			if rem[k] > 0 {
				rem[k]--

				continue
			}

			cmp.OnlyNative = append(cmp.OnlyNative, native.Issues[i])
		}
	}

	if cflintRun != nil {
		rem := make(map[FindingKey]int, len(matched))
		maps.Copy(rem, matched)

		for i := range cflintRun.Issues {
			k := keyOf(&cflintRun.Issues[i])
			if rem[k] > 0 {
				rem[k]--

				continue
			}

			cmp.OnlyCFLint = append(cmp.OnlyCFLint, cflintRun.Issues[i])
		}
	}

	pairAtOtherLines(&cmp)

	return cmp
}

// placeKey is a finding without its line: file, rule and variable, the
// variable compared without case, as CFML names are.
type placeKey struct {
	File, Rule, Variable string
}

func placeOf(iss *report.RunIssue) placeKey {
	k := keyOf(iss)

	return placeKey{File: k.File, Rule: k.Rule, Variable: strings.ToLower(firstLoc(iss.Issue).Variable)}
}

// pairAtOtherLines takes the findings left on both sides that differ only in
// their line out of OnlyNative and OnlyCFLint, and counts them as
// MatchedOtherLine. A finding with no variable is left as it is: without one
// two findings of a rule in a file cannot be told apart from two different
// ones.
func pairAtOtherLines(cmp *Comparison) {
	waiting := make(map[placeKey]int)

	for i := range cmp.OnlyCFLint {
		if k := placeOf(&cmp.OnlyCFLint[i]); k.Variable != "" {
			waiting[k]++
		}
	}

	paired := make(map[placeKey]int)
	native := cmp.OnlyNative[:0:0]

	for i := range cmp.OnlyNative {
		k := placeOf(&cmp.OnlyNative[i])
		if k.Variable != "" && waiting[k] > 0 {
			waiting[k]--
			paired[k]++
			cmp.MatchedOtherLine++

			continue
		}

		native = append(native, cmp.OnlyNative[i])
	}

	cflint := cmp.OnlyCFLint[:0:0]

	for i := range cmp.OnlyCFLint {
		if k := placeOf(&cmp.OnlyCFLint[i]); paired[k] > 0 {
			paired[k]--

			continue
		}

		cflint = append(cflint, cmp.OnlyCFLint[i])
	}

	cmp.OnlyNative, cmp.OnlyCFLint = native, cflint
}

func keyOf(iss *report.RunIssue) FindingKey {
	loc := firstLoc(iss.Issue)

	return FindingKey{
		File: filepath.ToSlash(filepath.Clean(loc.File)),
		Line: loc.Line,
		Rule: strings.ToUpper(strings.TrimSpace(iss.ID)),
	}
}

// FormatComparison formats a human-readable timing and per-rule parity summary
// comparing a native run against a CFLint run.
func FormatComparison(cmp *Comparison, nativeDur, cflintDur time.Duration, showSamples int) string {
	var b strings.Builder

	speedup := ""
	if nativeDur > 0 && cflintDur > 0 {
		speedup = fmt.Sprintf(" (%.1fx faster)", float64(cflintDur)/float64(nativeDur))
	}

	fmt.Fprintf(&b, "Timing: native %s vs cflint %s%s\n", nativeDur.Round(time.Millisecond), cflintDur.Round(time.Millisecond), speedup)
	fmt.Fprintf(&b, "Totals: %d matched, %d matched at another line, %d only-native, %d only-cflint\n\n", cmp.Matched, cmp.MatchedOtherLine, len(cmp.OnlyNative), len(cmp.OnlyCFLint))

	type counts struct{ onlyNative, onlyCFLint int }

	byRule := make(map[string]*counts)
	get := func(rule string) *counts {
		c := byRule[rule]
		if c == nil {
			c = &counts{}
			byRule[rule] = c
		}

		return c
	}

	for i := range cmp.OnlyNative {
		get(strings.ToUpper(cmp.OnlyNative[i].ID)).onlyNative++
	}

	for i := range cmp.OnlyCFLint {
		get(strings.ToUpper(cmp.OnlyCFLint[i].ID)).onlyCFLint++
	}

	if len(byRule) == 0 {
		b.WriteString("Exact parity: 0 differences across all rules.\n")

		return b.String()
	}

	rules := make([]string, 0, len(byRule))
	for r := range byRule {
		rules = append(rules, r)
	}

	slices.Sort(rules)

	fmt.Fprintf(&b, "%-36s %11s %11s\n", "RULE", "ONLY-NATIVE", "ONLY-CFLINT")

	for _, r := range rules {
		c := byRule[r]
		fmt.Fprintf(&b, "%-36s %11d %11d\n", r, c.onlyNative, c.onlyCFLint)
	}

	if showSamples > 0 && len(cmp.OnlyNative) > 0 {
		b.WriteString("\nSample only-native findings:\n")

		for i := range min(showSamples, len(cmp.OnlyNative)) {
			loc := firstLoc(cmp.OnlyNative[i].Issue)
			fmt.Fprintf(&b, "  %s:%d [%s] %s\n", loc.File, loc.Line, cmp.OnlyNative[i].ID, loc.Message)
		}
	}

	if showSamples > 0 && len(cmp.OnlyCFLint) > 0 {
		b.WriteString("\nSample only-cflint findings:\n")

		for i := range min(showSamples, len(cmp.OnlyCFLint)) {
			loc := firstLoc(cmp.OnlyCFLint[i].Issue)
			fmt.Fprintf(&b, "  %s:%d [%s] %s\n", loc.File, loc.Line, cmp.OnlyCFLint[i].ID, loc.Message)
		}
	}

	return b.String()
}

// RunPerFile runs engine on each file (or in-memory source) independently
// using up to workers goroutines and merges the results in input order.
//
// Running CFLint one file at a time avoids cross-file state leaks in CFLint
// 1.5.9 that silently drop findings in large batch runs.
func RunPerFile(ctx context.Context, engine Engine, files []string, sources []report.Source, workers int) (*report.Run, error) {
	n := len(files)
	if sources != nil {
		n = len(sources)
	}

	if n == 0 {
		return &report.Run{}, nil
	}

	if workers <= 0 {
		workers = min(max(1, runtime.GOMAXPROCS(0)), 8)
	}

	workers = min(workers, n)

	results := make([]*report.Run, n)
	errs := make([]error, n)

	jobs := make(chan int, n)
	for i := range n {
		jobs <- i
	}

	close(jobs)

	var wg sync.WaitGroup

	for range workers {
		wg.Go(func() {
			for idx := range jobs {
				if ctx.Err() != nil {
					errs[idx] = ctx.Err()

					continue
				}

				r := recovering("lint comparison panic", "", func() {
					if sources != nil {
						results[idx], errs[idx] = engine.LintContent(ctx, []report.Source{sources[idx]})
					} else {
						results[idx], errs[idx] = engine.Lint(ctx, []string{files[idx]})
					}
				})
				if r != nil {
					errs[idx] = fmt.Errorf("internal error: %v", r)
				}
			}
		})
	}

	wg.Wait()

	merged := &report.Run{}

	for i := range n {
		if errs[i] != nil {
			return nil, errs[i]
		}

		if results[i] != nil {
			if merged.Version == "" {
				merged.Version = results[i].Version
			}

			merged.Issues = append(merged.Issues, results[i].Issues...)
		}
	}

	return merged, nil
}
