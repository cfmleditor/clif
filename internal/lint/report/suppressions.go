package report

import (
	"cmp"
	"container/heap"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/confine"
	"github.com/cfmleditor/clif/internal/knownissues"
	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/vfs"
)

// The two suppression forms CFLint honours, with its own code-list rule
// (com.cflint.CFLint: CFLINTIGNORE_PATTERN and CFLINT_LINE_IGNORE_PATTERN): a
// list of word characters and commas, so "@CFLintIgnore A, B" suppresses A
// only — the space ends the list — and is counted as A only.
//
// They are read as the two expressions CFLint matches were, as a grep would
// read them, so a baseline counted before and after agree:
//
//	@CFLintIgnore\s+([\w,]+)
//	//\s*cflint\s+ignore:([\w,]+)
const (
	ignoreTagWord  = "@CFLintIgnore"
	lineIgnoreHead = "//"
)

// codeList reads the list of word characters and commas that starts at i, and
// returns it and where it ends; ok is false when it is empty.
func codeList(s string, i int) (list string, end int, ok bool) {
	end = i
	for end < len(s) && (lex.IsWord(s[end]) || s[end] == ',') {
		end++
	}

	return s[i:end], end, end > i
}

// ignoreTagLists is the code list of each `@CFLintIgnore LIST` in s, in order:
// FindAllStringSubmatch of `@CFLintIgnore\s+([\w,]+)`, group one.
func ignoreTagLists(s string) []string {
	var out []string

	for i := 0; ; {
		at := strings.Index(s[i:], ignoreTagWord)
		if at < 0 {
			return out
		}

		at += i
		start := at + len(ignoreTagWord)

		space := lex.SkipRegexpSpace(s, start)
		if space > start {
			if list, end, ok := codeList(s, space); ok {
				out = append(out, list)

				i = end

				continue
			}
		}

		i = at + 1
	}
}

// lineIgnoreLists is the code list of each `// cflint ignore:LIST` in s, in
// order: FindAllStringSubmatch of `//\s*cflint\s+ignore:([\w,]+)`, group one.
func lineIgnoreLists(s string) []string {
	var out []string

	for i := 0; ; {
		at := strings.Index(s[i:], lineIgnoreHead)
		if at < 0 {
			return out
		}

		at += i

		if list, end, ok := lineIgnoreAt(s, at+len(lineIgnoreHead)); ok {
			out = append(out, list)

			i = end

			continue
		}

		i = at + 1
	}
}

// lineIgnoreAt reads `\s*cflint\s+ignore:LIST` at i, just past a `//`.
func lineIgnoreAt(s string, i int) (list string, end int, ok bool) {
	i = lex.SkipRegexpSpace(s, i)

	rest, found := strings.CutPrefix(s[i:], "cflint")
	if !found {
		return "", 0, false
	}

	i = len(s) - len(rest)

	space := lex.SkipRegexpSpace(s, i)
	if space == i {
		return "", 0, false
	}

	rest, found = strings.CutPrefix(s[space:], "ignore:")
	if !found {
		return "", 0, false
	}

	return codeList(s, len(s)-len(rest))
}

// DisabledCodes reads `<!--- CFLINT-DISABLE [CODE1, CODE2] --->` on a line, as
// CFLint's CFLINT_DISABLE_PATTERN: the codes, in capitals. With none written it
// covers every rule, "LINE".
func DisabledCodes(line string) []string {
	const word = "CFLINT-DISABLE"

	idx := lex.IndexFold(line, word)
	if idx < 0 {
		return nil
	}

	rest, _, _ := strings.Cut(line[idx+len(word):], "---")

	rest = strings.TrimSpace(rest)
	if rest == "" {
		return []string{"LINE"}
	}

	var out []string

	for part := range strings.SplitSeq(rest, ",") {
		if code := strings.TrimSpace(part); code != "" {
			out = append(out, strings.ToUpper(code))
		}
	}

	return out
}

// Suppressions counts the suppression comments in a set of files.
type Suppressions struct {
	Total int            `json:"total"`
	Files int            `json:"files"`
	Rules map[string]int `json:"byRule"`
}

// CountSuppressions counts @CFLintIgnore tags, `// cflint ignore:` comments and
// CFLINT-DISABLE ones in files, by rule: each code a comment names counts once. Files counts the
// files holding at least one. It reads the source as a grep would, so a tag
// inside a string literal counts too; nothing in CFML puts one there.
func CountSuppressions(files []string) (*Suppressions, error) {
	s := &Suppressions{Rules: map[string]int{}}

	for _, f := range files {
		data, err := vfs.ReadRegular(f)
		if err != nil {
			return nil, err
		}

		n := s.add(string(data))
		if n > 0 {
			s.Files++
		}
	}

	return s, nil
}

// add counts the suppressions in one file's content, returning how many.
func (s *Suppressions) add(content string) int {
	n := 0

	for _, lists := range [][]string{ignoreTagLists(content), lineIgnoreLists(content)} {
		for _, list := range lists {
			for code := range strings.SplitSeq(list, ",") {
				if code = strings.TrimSpace(code); code != "" {
					// A rule's name is read in any case.
					s.Rules[strings.ToUpper(code)]++
					n++
				}
			}
		}
	}

	if lex.IndexFold(content, "CFLINT-DISABLE") >= 0 {
		for line := range strings.SplitSeq(content, "\n") {
			for _, code := range DisabledCodes(line) {
				s.Rules[code]++
				n++
			}
		}
	}

	s.Total += n

	return n
}

// RuleCount is one rule's count.
type RuleCount struct {
	Code  string
	Count int
}

// ByCount is the rules, most suppressed first, then by code.
func (s *Suppressions) ByCount() []RuleCount {
	out := make([]RuleCount, 0, len(s.Rules))
	for code, n := range s.Rules {
		out = append(out, RuleCount{Code: code, Count: n})
	}

	slices.SortFunc(out, func(a, b RuleCount) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Code, b.Code))
	})

	return out
}

// ReadSuppressionBaseline reads a baseline WriteSuppressionBaseline wrote.
func ReadSuppressionBaseline(path string) (*Suppressions, error) {
	data, err := vfs.ReadRegular(path)
	if err != nil {
		return nil, err
	}

	var s Suppressions
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("%s is not a suppression baseline: %w", path, err)
	}

	// One written before the counts went by capitals alone may hold a rule twice.
	rules := make(map[string]int, len(s.Rules))
	for code, n := range s.Rules {
		rules[strings.ToUpper(code)] += n
	}

	s.Rules = rules

	return &s, nil
}

// WriteSuppressionBaseline writes s as a baseline: JSON with the rules in code
// order, so a change to it reads as a one-line diff in review.
func WriteSuppressionBaseline(path string, s *Suppressions) error {
	out, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}

	return confine.Replace(path, append(out, '\n'), 0o644) // a baseline committed to the repository, read by everyone
}

// Change is how one count moved against the baseline. Code is empty for the
// total.
type Change struct {
	Code      string
	Was, Is   int
	IsNewRule bool
}

// Compare lists what rose and what fell between baseline and s: the total
// first, then each rule by code.
func Compare(baseline, s *Suppressions) (rose, fell []Change) {
	if s.Total != baseline.Total {
		c := Change{Was: baseline.Total, Is: s.Total}
		if s.Total > baseline.Total {
			rose = append(rose, c)
		} else {
			fell = append(fell, c)
		}
	}

	codes := slices.Sorted(maps.Keys(s.Rules))
	for code := range baseline.Rules {
		if _, ok := s.Rules[code]; !ok {
			codes = append(codes, code)
		}
	}

	slices.Sort(codes)

	for _, code := range slices.Compact(codes) {
		was, had := baseline.Rules[code]
		is := s.Rules[code]

		switch {
		case is > was:
			rose = append(rose, Change{Code: code, Was: was, Is: is, IsNewRule: !had})
		case is < was:
			fell = append(fell, Change{Code: code, Was: was, Is: is})
		}
	}

	return rose, fell
}

// NoteMark comes before a hint at the cause in an UNRESOLVED finding's message:
// `x.f (variable 'x' has no component ref; note: …)`. A baseline ignores the
// hint, so one written before a finding had it still lists that finding.
const NoteMark = "; note: "

func withoutNote(message string) string {
	before, _, found := strings.Cut(message, NoteMark)
	if !found {
		return message
	}

	return before + ")"
}

// measured are the rules whose message gives the size of the code in
// brackets, as in "Component is too long (532 lines)".
var measured = map[string]bool{
	"EXCESSIVE_ARGUMENTS": true, "EXCESSIVE_COMPONENT_LENGTH": true, "EXCESSIVE_FUNCTIONS": true,
	"EXCESSIVE_FUNCTION_LENGTH": true, "FUNCTION_TOO_COMPLEX": true,
}

// baselineMessage is the part of a finding's message a baseline goes by. Runs
// of whitespace count as one space, as a known-issues file writes them: a
// message quoting text of several lines was new against the baseline just
// written from it. The size a measured rule gives is left out, since each line
// added to a component that is too long, or taken from it, changes it.
func baselineMessage(code, message string) string {
	message = strings.Join(strings.Fields(withoutNote(message)), " ")

	switch {
	case code == "" || code == "UNRESOLVED":
		// A call added below a base that does not resolve is not a finding.
		return WithoutUncheckedCount(message)
	case code == "MISPLACED_SUPPRESSION":
		return withoutHiddenCount(message)
	case !measured[code]:
		return message
	}

	before, rest, _ := strings.Cut(message, "(")
	size, after, found := strings.Cut(rest, ")")

	digits := strings.TrimSuffix(size, " lines")
	if !found || digits == "" || strings.Trim(digits, "0123456789") != "" {
		return message
	}

	return before + after
}

// withoutHiddenCount is message without the number in "hides 3 findings".
func withoutHiddenCount(message string) string {
	before, rest, found := strings.Cut(message, " hides ")
	if !found {
		return message
	}

	return before + strings.TrimLeft(rest, "0123456789")
}

// baselineKey matches a finding to a baseline entry: the file, the rule and
// the message, not the line, so an edit above a finding does not make it new.
type baselineKey struct {
	file, code, message string
}

// Subtract removes from the run every issue the baseline already lists and
// returns how many it removed, and the baseline entries it found nothing for:
// findings since fixed, which a regenerated baseline would drop.
//
// A finding matches an entry with the same file, rule and message
// (baselineMessage), wherever it
// now is, since an edit above it moves it. Each entry matches one finding, so
// when a file has more findings of one kind than the baseline lists, the extra
// are new. Which of them is new is decided by line: each entry pairs with the
// nearest finding, the closest pairs first, so a finding added in the middle
// of a file is the one reported rather than one an edit pushed down. A
// baseline records no source text, so when an insertion moves an old finding
// exactly as far as a new one lands, the two cannot be told apart; the count
// is right either way.
func (run *Run) Subtract(baseline []knownissues.Entry) (matched int, stale []knownissues.Entry) {
	known, matched, stale := Listed(run.Issues, baseline)
	kept := run.Issues[:0]

	for i := range run.Issues {
		if !known[i] {
			kept = append(kept, run.Issues[i])
		}
	}

	run.Issues = kept

	return matched, stale
}

// Listed says which of found the baseline lists, as Subtract matches them, how
// many that is, and which entries matched nothing. An issue with no ID matches
// an entry with no code.
func Listed(found []RunIssue, baseline []knownissues.Entry) (known []bool, matched int, stale []knownissues.Entry) {
	entries := map[baselineKey][]int{}
	realPath := RealPaths()

	for i := range baseline {
		e := &baseline[i]
		k := baselineKey{realPath(e.Path), e.Code, baselineMessage(e.Code, e.Message)}
		entries[k] = append(entries[k], i)
	}

	issues := map[baselineKey][]int{}

	for i := range found {
		loc := FirstLocation(&found[i].Issue)
		k := baselineKey{realPath(loc.File), found[i].ID, baselineMessage(found[i].ID, loc.Message)}
		issues[k] = append(issues[k], i)
	}

	known = make([]bool, len(found))
	used := make([]bool, len(baseline))

	for k, idx := range issues {
		matched += pairNearest(found, idx, baseline, entries[k], known, used)
	}

	for i := range baseline {
		if !used[i] {
			stale = append(stale, baseline[i])
		}
	}

	slices.SortFunc(stale, func(a, b knownissues.Entry) int {
		return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.Line, b.Line))
	})

	return known, matched, stale
}

// RealPaths returns a function giving a file's path with the symlinks above it
// followed, so that a baseline and a run match when one was reached through a
// link, as a project under macOS's /tmp is. Folders are looked at once each.
func RealPaths() func(path string) string {
	dirs := map[string]string{}

	return func(path string) string {
		path = filepath.Clean(path)
		dir := filepath.Dir(path)

		resolved, seen := dirs[dir]
		if !seen {
			resolved = dir
			if followed, err := filepath.EvalSymlinks(dir); err == nil {
				resolved = followed
			}

			dirs[dir] = resolved
		}

		return filepath.Join(resolved, filepath.Base(path))
	}
}

type pairNode struct {
	line    int
	origIdx int
	isEntry bool
	prev    int
	next    int
	dead    bool
}

type pairCandidate struct {
	left     int
	right    int
	dist     int
	issueIdx int
	entryIdx int
}

type pairHeap []pairCandidate

func (h *pairHeap) Len() int { return len(*h) }

func (h *pairHeap) Less(i, j int) bool {
	s := *h
	if s[i].dist != s[j].dist {
		return s[i].dist < s[j].dist
	}

	if s[i].issueIdx != s[j].issueIdx {
		return s[i].issueIdx < s[j].issueIdx
	}

	return s[i].entryIdx < s[j].entryIdx
}

func (h *pairHeap) Swap(i, j int) {
	s := *h
	s[i], s[j] = s[j], s[i]
}

func (h *pairHeap) Push(x any) {
	if c, ok := x.(pairCandidate); ok {
		*h = append(*h, c)
	}
}

func (h *pairHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]

	return item
}

func makePairCandidate(nodes []pairNode, left, right int) pairCandidate {
	issueIdx, entryIdx := nodes[left].origIdx, nodes[right].origIdx
	if nodes[left].isEntry {
		issueIdx, entryIdx = nodes[right].origIdx, nodes[left].origIdx
	}

	return pairCandidate{
		left:     left,
		right:    right,
		dist:     nodes[right].line - nodes[left].line,
		issueIdx: issueIdx,
		entryIdx: entryIdx,
	}
}

// pairNearest matches the issues idx to the baseline entries ents, all with
// one key, closest lines first, marking each pair in known and used, and
// returns how many pairs it made.
//
// In 1D, the closest remaining opposite-type pair is always adjacent in line
// order, so a sorted doubly-linked list + min-heap computes the exact greedy
// closest-first matching in O(K log K) instead of O(K^3).
func pairNearest(issues []RunIssue, idx []int, baseline []knownissues.Entry, ents []int, known, used []bool) int {
	if len(idx) == 0 || len(ents) == 0 {
		return 0
	}

	nodes := make([]pairNode, 0, len(idx)+len(ents))
	for _, i := range idx {
		if known[i] {
			continue
		}

		// CFLint's lines are 1-based; a known-issues entry's are 0-based.
		nodes = append(nodes, pairNode{
			line:    FirstLocation(&issues[i].Issue).Line - 1,
			origIdx: i,
		})
	}

	for _, e := range ents {
		if used[e] {
			continue
		}

		nodes = append(nodes, pairNode{
			line:    baseline[e].Line,
			origIdx: e,
			isEntry: true,
		})
	}

	if len(nodes) < 2 {
		return 0
	}

	slices.SortFunc(nodes, func(a, b pairNode) int {
		if a.line != b.line {
			return cmp.Compare(a.line, b.line)
		}

		if a.isEntry != b.isEntry {
			if !a.isEntry {
				return -1
			}

			return 1
		}

		return cmp.Compare(a.origIdx, b.origIdx)
	})

	for i := range nodes {
		nodes[i].prev = i - 1
		if i+1 < len(nodes) {
			nodes[i].next = i + 1
		} else {
			nodes[i].next = -1
		}
	}

	h := make(pairHeap, 0, len(nodes))
	for i := 0; i+1 < len(nodes); i++ {
		if nodes[i].isEntry != nodes[i+1].isEntry {
			h = append(h, makePairCandidate(nodes, i, i+1))
		}
	}

	heap.Init(&h)

	n := 0

	for h.Len() > 0 {
		c, ok := heap.Pop(&h).(pairCandidate)
		if !ok || nodes[c.left].dead || nodes[c.right].dead {
			continue
		}

		nodes[c.left].dead = true
		nodes[c.right].dead = true
		known[c.issueIdx] = true
		used[c.entryIdx] = true
		n++

		l := nodes[c.left].prev
		r := nodes[c.right].next

		if l >= 0 {
			nodes[l].next = r
		}

		if r >= 0 {
			nodes[r].prev = l
		}

		if l >= 0 && r >= 0 && nodes[l].isEntry != nodes[r].isEntry {
			heap.Push(&h, makePairCandidate(nodes, l, r))
		}
	}

	return n
}
