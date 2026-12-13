//go:build ignore

// candidates_report writes a Markdown report of what `unresolved --json
// --candidates` found, one file per scan, for a person to evaluate: what each
// group of findings is missing, whether the method exists anywhere, and the
// liberal matches the scan offers for it, every one with its evidence.
//
//	go run scripts/candidates_report.go [-out <dir>] [-baseline <dir> [-show <n>]] name=report.json[@root] ...
//
// A root makes the report's paths relative to it. With -baseline, each scan is
// also compared finding by finding with <baseline>/<name>.json and the
// findings removed and added are printed (with -show, listed by reason): a count
// of either alone hides one file breaking while another is fixed. Nothing here resolves a finding; it
// only arranges them.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/cfmleditor/clif/internal/unresolved"
)

type candidate struct {
	File       string   `json:"file"`
	Line       uint32   `json:"line"`
	Confidence string   `json:"confidence"`
	Basis      []string `json:"basis"`
}

type finding struct {
	MethodEvidence *unresolved.MethodEvidence `json:"methodEvidence"`
	File           string                     `json:"file"`
	Line           uint32                     `json:"line"`
	Caller         string                     `json:"caller"`
	Variable       string                     `json:"variable"`
	Function       string                     `json:"function"`
	Reason         string                     `json:"reason"`
	Category       string                     `json:"category"`
	Candidates     []candidate                `json:"candidates"`
	CandidateCount int                        `json:"candidateCount"`
	Definitions    *int                       `json:"definitions"`
	Unchecked      int                        `json:"unchecked"`
}

type group struct {
	key      string
	findings []finding
}

var categories = []string{"variable", "return-type", "method", "object"}

var categoryTitle = map[string]string{
	"variable":    "Variable definitions — a receiver whose component is unknown",
	"return-type": "Return types — a call chained on a method that declares no component",
	"method":      "Method definitions — a method not found where it was looked for",
	"object":      "Object references — a component path that names no file",
}

func main() {
	out := flag.String("out", ".ai/docs/resolution-candidates", "directory to write the reports to")
	baseline := flag.String("baseline", "", "directory of earlier <name>.json reports to compare with")
	show := flag.Int("show", 0, "with -baseline, list the removed and added findings grouped by reason, up to this many examples a group")

	flag.Parse()

	if err := os.MkdirAll(*out, 0o755); err != nil {
		fail(err)
	}

	index := make([]string, 0, len(flag.Args()))

	patterns := make(batches)

	for _, arg := range flag.Args() {
		name, path, ok := strings.Cut(arg, "=")
		if !ok {
			fail(fmt.Errorf("argument %q is not name=report.json[@root]", arg))
		}

		path, root, _ := strings.Cut(path, "@")
		relRoot = strings.TrimSuffix(root, "/")

		data, err := os.ReadFile(path)
		if err != nil {
			fail(err)
		}

		var findings []finding
		if err := json.Unmarshal(data, &findings); err != nil {
			fail(fmt.Errorf("%s: %w", path, err))
		}

		patterns.add(name, findings)

		md := report(name, findings) + negativeTestSection(root, findings)
		if err := os.WriteFile(filepath.Join(*out, name+".md"), []byte(md), 0o644); err != nil {
			fail(err)
		}

		index = append(index, summaryRow(name, findings))

		if *baseline != "" {
			compare(name, filepath.Join(*baseline, name+".json"), path, *show)
		}
	}

	index = append(index, patterns.markdown())
	head := "| Scan | Findings | Object | Variable | Return type | Method | Method defined nowhere | With a high-confidence candidate |\n|---|---:|---:|---:|---:|---:|---:|---:|\n"
	if err := os.WriteFile(filepath.Join(*out, "summary.md"), []byte(head+strings.Join(index, "")), 0o644); err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "candidates_report:", err)
	os.Exit(1)
}

var relRoot string

// withoutCorpusDir is path without everything up to and including the last
// `/corpus/NAME/` that has a name and a slash after it, or path as it is:
// ReplaceAllString of `^.*/corpus/[^/]+/` with "". The prefix holds no newline,
// as `.` takes none.
func withoutCorpusDir(path string) string {
	const dir = "/corpus/"

	for end := len(path); ; {
		at := strings.LastIndex(path[:end], dir)
		if at < 0 {
			return path
		}

		// A candidate needs a prefix with no newline, and a name and a slash
		// after it; otherwise an earlier occurrence may still do.
		name := at + len(dir)
		if slash := strings.IndexByte(path[name:], '/'); slash > 0 && !strings.ContainsRune(path[:at], '\n') {
			return path[name+slash+1:]
		}

		// An occurrence may share its first slash with the one before it.
		end = at + len(dir) - 1
	}
}

func rel(path string) string {
	if relRoot != "" {
		if r, ok := strings.CutPrefix(path, relRoot+"/"); ok {
			return r
		}
	}

	return withoutCorpusDir(path)
}

// compare prints how a scan's findings differ from the baseline's, finding by
// finding: a count changed only by a number in its reason is not a change. The
// comparison is `clif unresolved-diff`'s, so the two cannot disagree.
func compare(name, basePath, path string, show int) {
	before, err := readCalls(basePath)
	if err != nil {
		fmt.Printf("%-10s  (no baseline: %v)\n", name, err)

		return
	}

	after, err := readCalls(path)
	if err != nil {
		fail(err)
	}

	opt := &unresolved.DiffOptions{Rel: rel}
	delta := unresolved.Diff(before, after, opt)
	unresolved.WriteDelta(os.Stdout, name, &delta, show, opt)
}

func readCalls(path string) ([]unresolved.Call, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var calls []unresolved.Call
	if err := json.Unmarshal(data, &calls); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	return calls, nil
}

func top(f *finding) *candidate {
	if len(f.Candidates) == 0 {
		return nil
	}

	return &f.Candidates[0]
}

func confidence(f *finding) string {
	if c := top(f); c != nil {
		return c.Confidence
	}

	return "none"
}

func defined(f *finding) int {
	if f.Definitions == nil {
		return -1
	}

	return *f.Definitions
}

func summaryRow(name string, fs []finding) string {
	by := map[string]int{}
	nowhere, high := 0, 0

	for i := range fs {
		f := &fs[i]
		by[f.Category]++

		if defined(f) == 0 {
			nowhere++
		}

		if confidence(f) == "high" {
			high++
		}
	}

	return fmt.Sprintf("| [%s](%s.md) | %d | %d | %d | %d | %d | %d | %d |\n", name, name, len(fs), by["object"], by["variable"], by["return-type"], by["method"], nowhere, high)
}

// groupKey is what a finding is grouped by: for a receiver, its name and the
// component offered for it; for a method, its name; for an object, the reason.
func groupKey(f *finding) string {
	switch f.Category {
	case "variable", "return-type":
		k := strings.ToLower(f.Variable)
		if f.Category == "return-type" {
			k = f.Reason
			if i := strings.Index(k, " (chain"); i >= 0 {
				k = k[:i]
			}
		}

		if c := top(f); c != nil {
			k += " → " + rel(c.File)
		}

		return k
	case "method":
		return strings.ToLower(f.Function)
	default:
		return f.Reason
	}
}

func report(name string, fs []finding) string {
	var b strings.Builder

	fmt.Fprintf(&b, "# %s — unresolved findings and candidates\n\n", name)
	b.WriteString("Every finding below is still reported. A candidate is a liberal match offered for a person to weigh, never an answer the resolver took: ")
	b.WriteString("**high** is the only component declaring every method the function calls on the receiver (or the only one, named like it); ")
	b.WriteString("**medium** is a sole match on weaker evidence, or the one named like the receiver among several; **low** is one of several. ")
	b.WriteString("*Defined* is how many indexed files declare a method of that name: 0 means it is missing from the workspace, more means the resolver could not connect the call to it.\n\n")

	b.WriteString("| Category | Findings | high | medium | low | none | method defined nowhere |\n|---|---:|---:|---:|---:|---:|---:|\n")

	for _, cat := range categories {
		n, nowhere := 0, 0
		conf := map[string]int{}

		for i := range fs {
			f := &fs[i]
			if f.Category != cat {
				continue
			}

			n++
			conf[confidence(f)]++

			if defined(f) == 0 {
				nowhere++
			}
		}

		fmt.Fprintf(&b, "| %s | %d | %d | %d | %d | %d | %d |\n", cat, n, conf["high"], conf["medium"], conf["low"], conf["none"], nowhere)
	}

	for _, cat := range categories {
		groups := map[string]*group{}

		var order []*group

		for i := range fs {
			f := fs[i]
			if f.Category != cat {
				continue
			}

			k := groupKey(&f)
			g, ok := groups[k]

			if !ok {
				g = &group{key: k}
				groups[k] = g
				order = append(order, g)
			}

			g.findings = append(g.findings, f)
		}

		if len(order) == 0 {
			continue
		}

		sort.SliceStable(order, func(i, j int) bool {
			if len(order[i].findings) != len(order[j].findings) {
				return len(order[i].findings) > len(order[j].findings)
			}

			return order[i].key < order[j].key
		})

		fmt.Fprintf(&b, "\n## %s\n\n", categoryTitle[cat])
		b.WriteString("| Findings | Group | Defined | Confidence | Evidence | Example |\n|---:|---|---:|---|---|---|\n")

		for _, g := range order {
			f := &g.findings[0]
			evidence := ""
			if c := top(f); c != nil {
				evidence = strings.Join(c.Basis, "; ")
				if f.CandidateCount > 1 {
					evidence += fmt.Sprintf(" (%d candidates)", f.CandidateCount)
				}
			}

			def := "?"
			if d := defined(f); d >= 0 {
				def = fmt.Sprint(d)
			}

			fmt.Fprintf(&b, "| %d | `%s` | %s | %s | %s | `%s:%d` %s |\n",
				len(g.findings), cell(g.key), def, confidence(f), cell(evidence), rel(f.File), f.Line+1, cell(f.Reason))
		}

		// Several candidates are listed in full, so a person can choose.
		var several []*group

		for _, g := range order {
			if g.findings[0].CandidateCount > 1 {
				several = append(several, g)
			}
		}

		if len(several) > 0 {
			b.WriteString("\n<details><summary>Groups with several candidates</summary>\n\n")

			for _, g := range several {
				f := &g.findings[0]
				fmt.Fprintf(&b, "- `%s` — %d finding(s), %d candidate(s):\n", cell(g.key), len(g.findings), f.CandidateCount)

				for _, c := range f.Candidates {
					line := ""
					if c.Line > 0 {
						line = fmt.Sprintf(":%d", c.Line+1)
					}

					fmt.Fprintf(&b, "  - %s `%s%s` — %s\n", c.Confidence, rel(c.File), line, strings.Join(c.Basis, "; "))
				}

				if f.CandidateCount > len(f.Candidates) {
					fmt.Fprintf(&b, "  - … %d more\n", f.CandidateCount-len(f.Candidates))
				}
			}

			b.WriteString("\n</details>\n")
		}
	}

	return b.String()
}

func cell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	if len(s) > 160 {
		s = s[:157] + "…"
	}

	return s
}

// negativeTestSection labels evidence in the report only. Keep the original
// findings in the candidate groups, baseline comparisons and editor.
func negativeTestSection(root string, findings []finding) string {
	if root == "" {
		return ""
	}
	base, err := filepath.Abs(root)
	if err != nil {
		return ""
	}
	dir, err := os.OpenRoot(base)
	if err != nil {
		return ""
	}
	defer dir.Close()
	var b strings.Builder
	var last string
	var lines []string
	for i := range findings {
		f := &findings[i]
		path, err := filepath.Rel(base, f.File)
		if err != nil || !filepath.IsLocal(path) {
			continue
		}
		lower := "/" + strings.ToLower(filepath.ToSlash(path))
		if !strings.Contains(lower, "/test/") && !strings.Contains(lower, "/tests/") && !strings.HasSuffix(lower, "spec.cfc") {
			continue
		}
		if path != last {
			last = path
			lines = nil
			info, err := dir.Stat(path)
			if err != nil || !info.Mode().IsRegular() || info.Size() > 8<<20 {
				continue
			}
			data, err := dir.ReadFile(path)
			if err != nil {
				continue
			}
			lines = strings.Split(string(data), "\n")
		}
		if !expectedMissingCall(lines, int(f.Line), f.Function) {
			continue
		}
		if b.Len() == 0 {
			b.WriteString("\n## Likely intentional missing calls\n\nThese tests explicitly expect a missing method or function. They remain in the totals above.\n\n")
		}
		fmt.Fprintf(&b, "- `%s:%d` — `%s`\n", cell(filepath.ToSlash(path)), f.Line+1, cell(f.Function))
	}
	return b.String()
}

func expectedMissingCall(lines []string, n int, name string) bool {
	if n < 0 || n+2 >= len(lines) || name == "" {
		return false
	}
	compact := func(line string) string { return strings.ToLower(strings.Join(strings.Fields(line), "")) }
	if !strings.Contains(compact(lines[n]), strings.ToLower(name)+"(") {
		return false
	}
	next := compact(lines[n+1])
	if !strings.HasPrefix(next, "fail(") || !strings.HasPrefix(compact(lines[n+2]), "}catch(") {
		return false
	}
	return strings.Contains(next, "missingmethod") || strings.Contains(next, "missingfunction") || strings.Contains(next, "nonexistentmethod")
}

// Summarize across scans without treating a name match as proof of ownership.
// Capture paths while relRoot still belongs to the current scan.
type batchSite struct {
	scan, file, symbol string
}

type batches map[string]map[batchSite]int

func (b batches) add(scan string, findings []finding) {
	for i := range findings {
		f := &findings[i]

		e := f.MethodEvidence
		if e == nil {
			continue
		}

		key := e.Relationship + " / " + e.NameStatus
		if b[key] == nil {
			b[key] = make(map[batchSite]int)
		}

		symbol := e.Function + "()"
		if f.Category == "variable" && f.Variable != "" {
			symbol = f.Variable
		}

		b[key][batchSite{scan, rel(f.File), strings.ToLower(symbol)}]++
	}
}

func (b batches) markdown() string {
	if len(b) == 0 {
		return ""
	}

	type row struct {
		key      string
		total    int
		examples []string
	}

	rows := make([]row, 0, len(b))

	for key, sites := range b {
		r := row{key: key}

		ranked := make([]batchSite, 0, len(sites))

		for site, count := range sites {
			r.total += count

			ranked = append(ranked, site)
		}

		sort.Slice(ranked, func(i, j int) bool {
			a, z := ranked[i], ranked[j]
			if sites[a] != sites[z] {
				return sites[a] > sites[z]
			}

			if a.scan != z.scan {
				return a.scan < z.scan
			}

			if a.file != z.file {
				return a.file < z.file
			}

			return a.symbol < z.symbol
		})

		for _, site := range ranked[:min(3, len(ranked))] {
			r.examples = append(r.examples, fmt.Sprintf("%d × %s/%s · %s", sites[site], cell(site.scan), cell(site.file), cell(site.symbol)))
		}

		rows = append(rows, r)
	}

	sort.Slice(rows, func(i, j int) bool {
		if rows[i].total != rows[j].total {
			return rows[i].total > rows[j].total
		}

		return rows[i].key < rows[j].key
	})

	var out strings.Builder
	out.WriteString("\n## Patterns across scans\n\n")
	out.WriteString("Only findings with method evidence are counted. Each scan counts independently. Examples group calls within a file by receiver for unknown variables and by method otherwise. A shared name alone cannot prove a binding.\n\n")
	out.WriteString("| Missing relationship / declaration status | Calls | Largest groups |\n|---|---:|---|\n")

	for _, r := range rows {
		fmt.Fprintf(&out, "| %s | %d | %s |\n", cell(r.key), r.total, strings.Join(r.examples, "<br>"))
	}

	return out.String()
}
