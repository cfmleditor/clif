//go:build ignore

// lint_report lints named code bases with an old and a new build of clif, says
// which findings differ and what each build cost.
//
//	go run scripts/lint_report.go [-old <ref|binary>] [-rules <codes>] [-reps <n>] [-out <dir>] name=dir ...
//
// -old is a git revision (built from an archive of it) or a clif binary; the
// new build is the working tree. Every native rule runs, opt-in ones included,
// unless -rules names them; a rule a build does not have is left out for both,
// and named. Builds run one at a time, so their timings do not share the
// machine. A finding is moved when its rule, file and message are unchanged and
// only its line or column differs. The changed findings are listed in
// <out>/<name>.diff. A rule whose findings differ between two runs of one build
// is named and left out, as its differences say nothing about the change; that
// takes -reps 2 or more. It exits 1 when any finding differs and 2 when it cannot
// run.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/cfmleditor/clif/internal/lint"
	"github.com/cfmleditor/clif/internal/lint/report"
)

type finding struct {
	Rule, File, Message string
	Line, Column        int
}

func (f finding) String() string {
	return fmt.Sprintf("%s:%d:%d: %s %s", f.File, f.Line, f.Column, f.Rule, f.Message)
}

// cost is what one run took.
type cost struct {
	wall, cpu time.Duration
	peakMB    int64
}

// unstable is the rules whose findings differ between runs of one build.
func unstable(runs [][]finding) []string {
	var rules []string

	for _, other := range runs[1:] {
		c := compare(runs[0], other)
		for _, f := range append(c.added, c.removed...) {
			rules = append(rules, f.Rule)
		}

		for _, m := range c.moved {
			rules = append(rules, m[0].Rule)
		}
	}

	slices.Sort(rules)

	return slices.Compact(rules)
}

func without(found []finding, rules []string) []finding {
	return slices.DeleteFunc(slices.Clone(found), func(f finding) bool { return slices.Contains(rules, f.Rule) })
}

type change struct {
	added, removed []finding
	moved          [][2]finding
}

// compare sorts the findings in only one of old and new into moved, added and
// removed. Identical findings pair off one for one.
func compare(old, new []finding) change {
	left := map[finding]int{}
	for _, f := range old {
		left[f]++
	}

	var fresh []finding

	for _, f := range new {
		if left[f] > 0 {
			left[f]--

			continue
		}

		fresh = append(fresh, f)
	}

	var gone []finding

	for f, n := range left {
		for range n {
			gone = append(gone, f)
		}
	}

	order := func(a, b finding) int { return strings.Compare(sortKey(a), sortKey(b)) }
	slices.SortFunc(gone, order)
	slices.SortFunc(fresh, order)

	// What is left of each rule, file and message pairs off in position order.
	unplaced := map[finding][]finding{}
	for _, f := range fresh {
		unplaced[anywhere(f)] = append(unplaced[anywhere(f)], f)
	}

	var c change

	for _, f := range gone {
		k := anywhere(f)
		if to := unplaced[k]; len(to) > 0 {
			c.moved = append(c.moved, [2]finding{f, to[0]})
			unplaced[k] = to[1:]

			continue
		}

		c.removed = append(c.removed, f)
	}

	for _, rest := range unplaced {
		c.added = append(c.added, rest...)
	}

	slices.SortFunc(c.added, order)

	return c
}

func anywhere(f finding) finding {
	f.Line, f.Column = 0, 0

	return f
}

func sortKey(f finding) string {
	return fmt.Sprintf("%s\x00%s\x00%09d\x00%09d\x00%s", f.File, f.Rule, f.Line, f.Column, f.Message)
}

var unknownRule = regexp.MustCompile(`--rules (\S+): no such native rule`)

// run lints dir once. The exit status 1 means findings, not failure.
func run(bin, dir string, rules []string) ([]finding, cost, error) {
	// --strict: a linting.minSeverity in the code base would drop rules unsaid.
	cmd := exec.Command(bin, "lint", "--engine", "native", "--strict", "--format", "json", "--rules", strings.Join(rules, ","), ".")
	cmd.Dir = dir

	var out, errOut bytes.Buffer

	cmd.Stdout, cmd.Stderr = &out, &errOut

	start := time.Now()
	err := cmd.Run()
	c := cost{wall: time.Since(start)}

	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
		return nil, c, fmt.Errorf("%s in %s: %w\n%s", bin, dir, err, errOut.String())
	}

	if ru, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage); ok {
		c.cpu = cmd.ProcessState.UserTime() + cmd.ProcessState.SystemTime()
		c.peakMB = int64(ru.Maxrss) / 1024

		if runtime.GOOS == "darwin" {
			c.peakMB /= 1024 // bytes there, kilobytes elsewhere
		}
	}

	var decoded struct {
		Issues []report.Issue `json:"issues"`
	}

	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		return nil, c, fmt.Errorf("%s in %s: reading its report: %w\n%s", bin, dir, err, errOut.String())
	}

	var found []finding

	for _, issue := range decoded.Issues {
		for _, l := range issue.Locations {
			found = append(found, finding{Rule: issue.ID, File: l.File, Message: l.Message, Line: l.Line, Column: l.Column})
		}
	}

	return found, c, nil
}

// shared is rules without those one of the builds does not have.
func shared(bins, rules []string) ([]string, error) {
	empty, err := os.MkdirTemp("", "lint-report-empty")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(empty)

	for _, bin := range bins {
		for {
			_, _, err := run(bin, empty, rules)
			if err == nil {
				break
			}

			m := unknownRule.FindStringSubmatch(err.Error())
			if m == nil {
				return nil, err
			}

			fmt.Printf("leaving out %s, which %s does not have\n", m[1], filepath.Base(bin))
			rules = slices.DeleteFunc(rules, func(r string) bool { return r == m[1] })

			// An empty --rules runs every rule, which was not asked for.
			if len(rules) == 0 {
				return nil, errors.New("no rule asked for is in both builds")
			}
		}
	}

	return rules, nil
}

// build puts the clif of rev, or of the working tree when rev is "", at out.
func build(rev, out string) error {
	dir := "."

	if rev != "" {
		tmp, err := os.MkdirTemp("", "lint-report-src")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)

		tarball := filepath.Join(tmp, "src.tar")
		if msg, err := exec.Command("git", "archive", "-o", tarball, rev).CombinedOutput(); err != nil {
			return fmt.Errorf("git archive %s: %w\n%s", rev, err, msg)
		}

		if msg, err := exec.Command("tar", "-xf", tarball, "-C", tmp).CombinedOutput(); err != nil {
			return fmt.Errorf("unpacking %s: %w\n%s", rev, err, msg)
		}

		dir = tmp
	}

	cmd := exec.Command("go", "build", "-o", out, "./cmd/clif")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")

	if msg, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("building %q: %w\n%s", rev, err, msg)
	}

	return nil
}

func median(costs []cost) cost {
	sort.Slice(costs, func(i, j int) bool { return costs[i].wall < costs[j].wall })

	return costs[len(costs)/2]
}

func writeDiff(path string, c change) error {
	var b strings.Builder

	for _, f := range c.removed {
		fmt.Fprintf(&b, "- %s\n", f)
	}

	for _, f := range c.added {
		fmt.Fprintf(&b, "+ %s\n", f)
	}

	for _, m := range c.moved {
		fmt.Fprintf(&b, "~ %s -> %d:%d\n", m[0], m[1].Line, m[1].Column)
	}

	return os.WriteFile(path, []byte(b.String()), 0o600)
}

func byRule(c change) string {
	counts := map[string][3]int{}
	bump := func(rule string, i int) {
		n := counts[rule]
		n[i]++
		counts[rule] = n
	}

	for _, f := range c.added {
		bump(f.Rule, 0)
	}

	for _, f := range c.removed {
		bump(f.Rule, 1)
	}

	for _, m := range c.moved {
		bump(m[0].Rule, 2)
	}

	rules := make([]string, 0, len(counts))
	for r := range counts {
		rules = append(rules, r)
	}

	slices.Sort(rules)

	var b strings.Builder
	for _, r := range rules {
		fmt.Fprintf(&b, "    %-36s +%d -%d ~%d\n", r, counts[r][0], counts[r][1], counts[r][2])
	}

	return b.String()
}

func main() {
	old := flag.String("old", "main", "git revision or clif binary to compare with")
	list := flag.String("rules", "", "rule codes, comma-separated (default: every native rule)")
	reps := flag.Int("reps", 3, "timed runs of each build; the median is reported")
	out := flag.String("out", "target/lint-report", "where the builds and differences go")
	flag.Parse()

	differs, err := compareSets(*old, *list, *out, *reps, flag.Args())
	if err != nil {
		fmt.Fprintln(os.Stderr, "lint-report:", err)
		os.Exit(2)
	}

	if differs {
		os.Exit(1)
	}
}

func compareSets(old, list, out string, reps int, sets []string) (bool, error) {
	if len(sets) == 0 || reps < 1 {
		return false, errors.New("usage: lint_report.go [-old <ref|binary>] [-rules <codes>] [-reps <n>] [-out <dir>] name=dir ...")
	}

	out, err := filepath.Abs(out)
	if err != nil {
		return false, err
	}

	if err := os.MkdirAll(out, 0o750); err != nil {
		return false, err
	}

	newBin, oldBin := filepath.Join(out, "clif-new"), old
	if info, err := os.Stat(old); err == nil && info.Mode().IsRegular() {
		if oldBin, err = filepath.Abs(old); err != nil {
			return false, err
		}
	} else {
		oldBin = filepath.Join(out, "clif-old")
		if err := build(old, oldBin); err != nil {
			return false, err
		}
	}

	if err := build("", newBin); err != nil {
		return false, err
	}

	rules := lint.DefaultRegistry.Codes()
	if list != "" {
		rules = strings.Split(list, ",")
	}

	if rules, err = shared([]string{oldBin, newBin}, rules); err != nil {
		return false, err
	}

	differs := false

	for _, set := range sets {
		name, dir, ok := strings.Cut(set, "=")
		if !ok || name == "" || dir == "" {
			return false, fmt.Errorf("%s is not name=dir", set)
		}

		var (
			costs [2][]cost
			found [2][][]finding
		)

		// Alternate, so that a warming file cache favours neither.
		for range reps {
			for i, bin := range []string{oldBin, newBin} {
				f, c, err := run(bin, dir, rules)
				if err != nil {
					return false, err
				}

				found[i] = append(found[i], f)
				costs[i] = append(costs[i], c)
			}
		}

		noisy := append(unstable(found[0]), unstable(found[1])...)
		slices.Sort(noisy)
		noisy = slices.Compact(noisy)

		before, after := without(found[0][0], noisy), without(found[1][0], noisy)

		c := compare(before, after)
		if err := writeDiff(filepath.Join(out, name+".diff"), c); err != nil {
			return false, err
		}

		o, n := median(costs[0]), median(costs[1])
		fmt.Printf("%s: %d findings old, %d new: %d added, %d removed, %d moved\n", name, len(before), len(after), len(c.added), len(c.removed), len(c.moved))
		for _, r := range noisy {
			fmt.Printf("    left out %s: it varies between runs of one build\n", r)
		}

		fmt.Print(byRule(c))
		fmt.Printf("    wall %.2fs -> %.2fs, cpu %.2fs -> %.2fs, peak %dMB -> %dMB\n",
			o.wall.Seconds(), n.wall.Seconds(), o.cpu.Seconds(), n.cpu.Seconds(), o.peakMB, n.peakMB)

		differs = differs || len(c.added)+len(c.removed)+len(c.moved) > 0
	}

	return differs, nil
}
