package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/cfmleditor/clif/internal/confine"
	docsources "github.com/cfmleditor/clif/internal/docs/sources"
	"github.com/cfmleditor/clif/internal/vfs"
)

const (
	outFile = "internal/docs/generated_docs.go"

	// sourcesFile records which doc source each entry came from. It is
	// committed beside outFile, so the next regeneration can tell when an
	// entry that was Lucee's now comes from cfdocs: same name, Adobe's
	// signature, nothing removed for removedEntries to see.
	sourcesFile = "internal/docs/generated_sources.txt"

	// orderFile, written by pipeline.assemble (the only place the
	// order is written down), names the doc sources from lowest precedence to
	// highest, each with the directory its files are read from, in place.
	orderFile = "docs/data/order"

	// lockFile pins each fetched source; stagedMarkers names the file each
	// fetch writes its staged version to, once the staged copy is in place.
	lockFile = "docs/sources.lock"

	// retainedSource is docs/retained. Its files are this repository's own,
	// written by hand, so a mistake in one is always refused, never skipped.
	retainedSource = docsources.Retained
)

// stagedMarkers maps each fetched source to the file holding what it was
// staged at (fetchCFDocs removes it before a swap, and writes it
// only once the new copy is whole).
var stagedMarkers = map[string]string{"cfdocs": "docs/.sha-cfdocs"}

// baselineRef is the commit whose committed files are the baseline: HEAD,
// unless DOCS_BASELINE_REF names another. CI names what main held before, so
// a PR whose own commit already holds a lossy regeneration (its HEAD then has
// nothing to miss) is still compared with what it would change.
func baselineRef() string {
	r := strings.TrimSpace(os.Getenv("DOCS_BASELINE_REF"))
	if r == "" {
		return "HEAD"
	}

	// git would take a value starting with "-" for an option, not a commit.
	if strings.HasPrefix(r, "-") {
		refuse(fmt.Sprintf("DOCS_BASELINE_REF=%q is not a commit: it starts with \"-\".", r))
	}

	return r
}

// repoRelative gives path relative to the working directory, the
// repository's root (the generator runs from there), for `git show REF:./…`,
// which reads an absolute path as one inside the commit and finds nothing. A
// path outside the repository is refused: there is no copy of it at a base.
func repoRelative(path string) string {
	if path == "" {
		return path
	}

	wd, err := os.Getwd()
	if err != nil {
		refuse("Cannot find the working directory: " + err.Error())
	}

	abs := path
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(wd, abs)
	}

	// Relative or absolute alike: "../x" is as far outside as "/x", and the
	// repository itself names no file. The directory is compared with its
	// symlinks resolved (confine.Resolve, through any part not there yet),
	// so another spelling of the repository's path (/tmp and /private/tmp
	// on macOS) is inside; the final name is kept as given, so git reads
	// the file the variable names, not what a link there points to.
	roots := confine.Roots(wd)

	dir, err := confine.Resolve(filepath.Dir(abs))
	if err != nil || len(roots) == 0 {
		refuse(fmt.Sprintf("Cannot resolve DOCS_ALLOWED_REMOVALS_FILE=%q: %v", path, err))
	}

	full := filepath.Join(dir, filepath.Base(abs))

	rel, err := filepath.Rel(roots[0], full)
	if err != nil || !confine.Within(full, roots) || rel == "." {
		refuse(fmt.Sprintf("DOCS_ALLOWED_REMOVALS_FILE=%q is outside the repository, so has no copy at a base to compare with.", path))
	}

	return filepath.ToSlash(rel)
}

// git reads repository state using the driver's cancellable context.
func git(args ...string) ([]byte, error) {
	checkStopped()

	return runCommand("git", args...)
}

// gitOK reports whether git with args succeeds.
func gitOK(args ...string) bool {
	_, err := git(args...)

	return err == nil
}

// resolves reports whether ref names a commit. HEAD's answer comes from
// gitInfo, the one the banner's notes use, so the baseline read and the
// banner cannot disagree about it within one run.
func resolves(ref string) bool {
	if ref == "HEAD" {
		return gitInfo().head
	}

	_, err := git("rev-parse", "--verify", "--quiet", ref+"^{commit}")

	return err == nil
}

// baselineStatus says what reading a committed file found. Each case is its
// own value, not a combination of nils and errors to reassemble: confusing
// "could not read the baseline" with "there is none" would let
// DOCS_ALLOW_REMOVALS=1 drop it without anyone meaning to.
type baselineStatus int

const (
	baselinePresent    baselineStatus = iota // the file at the ref: data holds it, never nil
	baselineAbsent                           // the ref has no such file
	baselineNoGit                            // git is missing, or distrusts this checkout
	baselineNoRef                            // the ref does not resolve (no commits yet, a corrupt ref)
	baselineUnreadable                       // the ref has it, but git failed to read it (err says why)
)

// committed reads a generated file as committed at baselineRef, never as it
// is on disk: an uncommitted regeneration that already lost entries must not
// become the baseline the next one is compared with.
//
// "REF:./path" is relative to the working directory; "REF:path" would be
// relative to the repository root, and miss when clif is a subdirectory of
// another repository (vendored, or in a monorepo).
func committed(ref, path string) (status baselineStatus, data []byte, err error) {
	g := gitInfo()
	if !g.available {
		return baselineNoGit, nil, nil
	}

	if !resolves(ref) {
		return baselineNoRef, nil, nil
	}

	at, err := atRef(ref, path)
	if err != nil {
		return baselineUnreadable, nil, err
	}

	if !at {
		return baselineAbsent, nil, nil
	}

	b, err := git("show", ref+":./"+path)
	if err != nil {
		return baselineUnreadable, nil, fmt.Errorf("git show %s:./%s: %w", ref, path, err)
	}

	if b == nil {
		b = []byte{}
	}

	return baselinePresent, b, nil
}

// atRef reports whether ref has path (relative to the working directory).
// ls-tree lists the path when ref has it and nothing when it does not; it
// fails only when git does.
func atRef(ref, path string) (bool, error) {
	listed, err := git("ls-tree", "--name-only", ref, "--", path)
	if err != nil {
		return false, fmt.Errorf("git ls-tree %s -- %s: %w", ref, path, err)
	}

	return strings.TrimSpace(string(listed)) != "", nil
}

// gitState is what git can say here, asked once per run (gitInfo), so the
// checks and the banner cannot get different answers within one run.
type gitState struct {
	// available: git is installed, trusts this checkout, and the checkout is
	// clif's (this script is tracked in it). A source tarball unpacked inside
	// some other repository (a dotfiles home, say) is inside a work tree, but
	// not one that has ever held these files, and asking it about HEAD would
	// give wrong answers ("not committed").
	available bool
	// head: HEAD resolves to a commit.
	head bool
}

var gitInfo = sync.OnceValue(func() gitState {
	g := gitState{
		available: gitOK("ls-files", "--error-unmatch", "--", "go.mod"),
	}
	g.head = g.available && gitOK("rev-parse", "--verify", "--quiet", "HEAD")

	return g
})

// sourced is an entry with the file and source it came from.
type sourced struct {
	Entry
	file, source string
}

type Param struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Type        string            `json:"type"`
	Required    bool              `json:"required"`
	RawValues   []json.RawMessage `json:"values"`
}

func (p *Param) Values() []string {
	var out []string

	for _, raw := range p.RawValues {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			out = append(out, s)
		} else {
			out = append(out, strings.TrimSpace(string(raw)))
		}
	}

	return out
}

type Entry struct {
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Syntax      string  `json:"syntax"`
	Member      string  `json:"member"`
	Script      string  `json:"script"`
	Returns     string  `json:"returns"`
	Type        string  `json:"type"`
	Params      []Param `json:"params"`
	// MemberDetails is the member-function form a source records for a
	// function: `"abc".reFindNoCase( … )` is rEFindNoCase on a string.
	MemberDetails *struct {
		Name string `json:"name"`
		Type string `json:"type"`
	} `json:"member_details"`
}

// refuse stops without writing anything, and exits 1.
func refuse(reason ...string) {
	bar := strings.Repeat("=", 78)
	fmt.Fprintln(os.Stderr, bar)
	fmt.Fprintf(os.Stderr, "DOCS NOT REGENERATED: %s on disk was not rewritten.\n\n", outFile)

	for _, r := range reason {
		fmt.Fprintln(os.Stderr, r)
	}

	// Say when the files on disk are not the committed ones: changed since (an
	// earlier DOCS_ALLOW_REMOVALS run, an edit), or never committed at all,
	// which git diff cannot see. `make build` compiles whatever is on disk.
	// Without git (a tarball, a checkout git distrusts) or a HEAD, it cannot be
	// told, and "not committed" would be false: say nothing.
	files := []string{outFile, sourcesFile}
	if g := gitInfo(); !g.available || !g.head {
		files = nil
	}

	for _, f := range files {
		var note string

		at, err := atRef("HEAD", f)
		switch {
		case err != nil:
			continue // git cannot say: no note rather than a wrong one
		case !at:
			note = "is not committed" // at HEAD; staged is not committed
		default:
			_, err := git("diff", "--quiet", "HEAD", "--", f)

			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
				note = "differs from HEAD's"
			}
		}

		if note != "" {
			fmt.Fprintf(os.Stderr, "\nNote: %s on disk %s (`git checkout -- %s` restores the committed one).\n", f, note, f)
		}
	}

	fmt.Fprintln(os.Stderr, bar)
	exit(1)
}

// checkPins refuses unless every source docs/sources.lock pins was staged at
// exactly that version: docs from a version nobody pinned (a fetch that
// failed after the pin moved, leaving the old copy staged) must not be
// written, however few entries they would change.
func checkPins() {
	read := func(path string) (map[string]string, error) {
		b, err := vfs.ReadRegular(path)
		if err != nil {
			return nil, err
		}

		return docsources.ReadPairs(path, b)
	}

	pins, err := read(lockFile)
	if err != nil {
		refuse("Cannot read the pins: "+err.Error(), "Restore docs/sources.lock from git, or `make docs-bump`.")
	}

	var off []string

	for src := range stagedMarkers {
		if pins[src] == "" {
			off = append(off, fmt.Sprintf("%s: not pinned in %s at all", src, lockFile))
		}
	}

	for src, pin := range pins {
		got := ""

		if marker, ok := stagedMarkers[src]; ok {
			if b, err := vfs.ReadRegular(marker); err == nil {
				got = strings.TrimSpace(string(b))
			}
		}

		if got != pin {
			if got == "" {
				got = "nothing"
			}

			off = append(off, fmt.Sprintf("%s: staged %s, pinned %s", src, got, pin))
		}
	}

	if len(off) > 0 {
		sort.Strings(off)
		refuse(append(append([]string{"Staged docs are not the versions docs/sources.lock pins:"}, off...),
			"", "Rerun `make docs` (which fetches the pinned versions), or `make docs-bump` to move the pins.")...)
	}
}

type removalAcceptance struct {
	ref, file, from string
	accept          docsources.Acceptance
	leftOver        []string
	baseLines       map[string]string
	baseBroken      bool
}

func generate() {
	order, dirs := readOrder()
	entries, sources := pickEntries(readSources(order, dirs))
	checkRemovals(sources, order)

	if err := os.MkdirAll("internal/docs", 0o755); err != nil { //nolint:gosec // generated docs retain the repository's public directory mode
		fmt.Fprintln(os.Stderr, err)
		exit(1)
	}

	out := renderEntries(entries)
	manifest := renderManifest(sources, order)

	// No child writes these files. Keep both renames synchronous while this
	// process holds the lock; act on a pending stop once the pair is complete.
	checkStopped()
	clearStaleTemps(outFile, sourcesFile)

	if err := writeAll([]generated{{path: outFile, data: out}, {path: sourcesFile, data: manifest}}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		exit(1)
	}

	checkStopped()

	fmt.Fprintf(os.Stderr, "generated %s with %d entries, and %s\n", outFile, len(entries), sourcesFile)
}

func readOrder() ([]string, map[string]string) {
	checkStopped()

	ob, err := vfs.ReadRegular(orderFile)
	if err != nil {
		refuse(fmt.Sprintf("No %s: run `make docs` first (fetches cfdocs and assembles the order).", orderFile))
	}

	checkPins()
	// Each line names a source and the directory its files are read from, in
	// place: docs/src/cfdocs (the staged fetch), docs/retained and docs/lucee
	// (committed). Nothing is copied, so no copy can go stale.
	var order []string

	dirs := map[string]string{}

	for i, l := range docsources.Lines(ob) {
		f := strings.Fields(l)
		if len(f) == 0 {
			continue
		}

		if len(f) != 2 || dirs[f[0]] != "" {
			refuse(fmt.Sprintf("%s:%d: want \"<source> <directory>\" once per source, have %q", orderFile, i+1, l),
				"Rerun `make docs`.")
		}

		order = append(order, f[0])
		dirs[f[0]] = f[1]
	}

	return order, dirs
}

func readSources(order []string, dirs map[string]string) []sourced {
	// Every docs/retained file must parse: one skipped would vanish without a
	// word. A fetched one that does not is reported (below). A retained file
	// must also be an entry: upstream ships listing files (all.json, functions.json) of
	// other types, but a retained file with "Function" for its type is a
	// mistake that would otherwise drop the entry it was kept for.
	var (
		all                []sourced
		broken, brokenOurs []string
	)

	for _, src := range order {
		files, err := filepath.Glob(filepath.Join(dirs[src], "*.json"))
		if err != nil {
			refuse(fmt.Sprintf("Cannot list %s: %v", dirs[src], err))
		}
		// A source with no files at all (its directory moved, deleted, or
		// emptied after the order was written) would otherwise pass for one
		// that documents nothing, and with DOCS_ALLOW_REMOVALS=1 take all its
		// entries out unnoticed. docs/retained alone may be empty: its last
		// file goes once Lucee documents that name again.
		if len(files) == 0 && src != retainedSource {
			refuse(fmt.Sprintf("%s (the %s docs) holds no JSON files.", dirs[src], src),
				"Run `make docs` (cfdocs), or restore docs/lucee from git.")
		}

		for _, f := range files {
			checkStopped()
			// docs/retained is written by hand here: a file there that does
			// not parse, or names no valid entry, is a mistake to fix, and
			// refused. Upstream's files (the fetched cfdocs, the vendored
			// docs/lucee, kept byte for byte as downloaded) are upstream's to
			// fix: skipped with a warning. `make docs-bump` refuses to vendor
			// a broken Lucee file in the first place.
			bad := &broken
			if src == retainedSource {
				bad = &brokenOurs
			}

			data, err := vfs.ReadRegular(f)
			if err != nil {
				*bad = append(*bad, err.Error())

				continue
			}

			var e Entry
			if err := json.Unmarshal(data, &e); err != nil {
				*bad = append(*bad, fmt.Sprintf("%s: %v", f, err))

				continue
			}

			if e.Type != "function" && e.Type != "tag" {
				if src == retainedSource {
					*bad = append(*bad, fmt.Sprintf("%s: type %q, want \"function\" or \"tag\"", f, e.Type))
				}

				continue
			}
			// A name is an identifier. One with whitespace or a control
			// character ("abs ", a stray newline) would be written into
			// generated_sources.txt as-is, and then never match (a removal
			// nobody can make) or break the file for every later run.
			if !docsources.ValidName(e.Name) {
				*bad = append(*bad, fmt.Sprintf("%s: name %q is empty or holds whitespace or a control character", f, e.Name))

				continue
			}

			all = append(all, sourced{Entry: e, file: filepath.Base(f), source: src})
		}
	}

	if len(brokenOurs) > 0 {
		refuse(append([]string{"Broken docs/retained files:"}, brokenOurs...)...)
	}
	// A broken upstream file is upstream's to fix, and refusing every
	// regeneration until they do would hold back all their other updates.
	// It is skipped, loudly; if that costs an entry the committed docs had,
	// the removal check below refuses for it by name. (cfdocs has shipped
	// cfcatch.json and cfcol.json with markup in them, hidden for as long as
	// Lucee's same-named files overwrote them.)
	for _, b := range broken {
		fmt.Fprintf(os.Stderr, "warning: skipping an unreadable upstream doc file: %s\n", b)
	}

	if len(all) == 0 {
		refuse("No entries in any doc source: run `make docs` first.")
	}

	return all
}

func pickEntries(all []sourced) ([]Entry, map[string]string) {
	cands := make([]docsources.Candidate, len(all))
	for i := range all {
		e := &all[i]
		cands[i] = docsources.Candidate{Key: docsources.Key(e.Type, e.Name), Source: e.source, File: e.file}
	}

	keep, sameSource, shadowed := docsources.Pick(cands)

	kept := make([]sourced, len(keep))
	for i, idx := range keep {
		kept[i] = all[idx]
	}
	// Two docs/retained files for one name are a mistake here, whatever
	// outranks them today (one would be silently dropped, with its signature,
	// the day Lucee stops documenting the name): refused. Upstream's alias or
	// leftover is upstream's to sort out: Pick keeps the later file, noted.
	retainedFiles := map[string][]string{}

	for _, c := range cands {
		if c.Source == retainedSource {
			retainedFiles[c.Key] = append(retainedFiles[c.Key], c.File)
		}
	}

	var twiceOurs []string

	for k, files := range retainedFiles {
		if len(files) > 1 {
			twiceOurs = append(twiceOurs, k+": "+strings.Join(files, ", "))
		}
	}

	if len(twiceOurs) > 0 {
		sort.Strings(twiceOurs)
		refuse(append([]string{"docs/retained documents a name twice; keep one file per name:"}, twiceOurs...)...)
	}

	for _, d := range sameSource {
		if d.Source != retainedSource {
			fmt.Fprintf(os.Stderr, "note: one source documents a name twice, keeping the later file: %s\n", d)
		}
	}

	for _, f := range shadowed {
		fmt.Fprintf(os.Stderr, "note: a higher source documents docs/retained/%s again; it can be deleted\n", f)
	}

	borrowValues(kept, all)

	entries := make([]Entry, 0, len(kept))

	sources := make(map[string]string, len(kept))
	for i := range kept {
		e := &kept[i]
		entries = append(entries, e.Entry)
		sources[docsources.Key(e.Type, e.Name)] = e.source
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Type != entries[j].Type {
			return entries[i].Type == "tag"
		}

		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})

	return entries, sources
}

// borrowValues gives a tag's attribute the values another source lists for it
// when the source the tag is taken from lists none: Lucee's docs outrank
// cfdocs, and name an attribute's values only in its description.
func borrowValues(kept, all []sourced) {
	type attribute struct{ tag, name string }

	values := map[attribute][]json.RawMessage{}

	for i := range all {
		if all[i].Type != "tag" {
			continue
		}

		for j := range all[i].Params {
			p := &all[i].Params[j]

			// `(component name)` describes a value.
			listed := slices.DeleteFunc(slices.Clone(p.RawValues), func(raw json.RawMessage) bool {
				return strings.HasPrefix(strings.Trim(string(raw), "\" "), "(")
			})
			if len(listed) > 0 {
				values[attribute{strings.ToLower(all[i].Name), strings.ToLower(p.Name)}] = listed
			}
		}
	}

	for i := range kept {
		e := &kept[i]
		if e.Type != "tag" {
			continue
		}

		// The entries of all share their parameters with kept.
		params := slices.Clone(e.Params)

		for j := range params {
			p := &params[j]
			if len(p.RawValues) == 0 {
				p.RawValues = values[attribute{strings.ToLower(e.Name), strings.ToLower(p.Name)}]
			}
		}

		e.Params = params
	}
}

func readAcceptance(ref string) *removalAcceptance {
	allowedFile := repoRelative(os.Getenv("DOCS_ALLOWED_REMOVALS_FILE"))
	// A symlink would be read here through the link, but `git show` at the
	// base gives the link's own text, a path, which then cannot parse: every
	// left-over line would count as added and accept a loss again.
	if info, err := os.Lstat(allowedFile); allowedFile != "" && err == nil && info.Mode()&os.ModeSymlink != 0 {
		refuse(allowedFile + " is a symlink: it must be the file itself, as git compares it with the base's copy.")
	}

	acceptFrom := "DOCS_ALLOW_REMOVALS"

	var (
		accept    docsources.Acceptance
		leftOver  []string
		baseLines map[string]string
	)

	baseBroken := false

	if allowedFile != "" {
		acceptFrom = allowedFile

		if os.Getenv("DOCS_ALLOW_REMOVALS") != "" {
			refuse("DOCS_ALLOW_REMOVALS and DOCS_ALLOWED_REMOVALS_FILE are both set: use one.")
		}

		b, err := vfs.ReadRegular(allowedFile)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			refuse("Cannot read " + allowedFile + ": " + err.Error())
		}

		lines, err := docsources.ParseAllowedRemovals(allowedFile, b)
		if err != nil {
			refuse(err.Error())
		}

		baseStatus, baseRaw, baseErr := committed(ref, allowedFile)
		if baseStatus == baselineUnreadable {
			refuse(fmt.Sprintf("Could not read %s at %s: %v", allowedFile, ref, baseErr))
		}
		// The base's copy only says which lines are left over. One that no
		// longer parses (a rule since tightened, a bad push to main) must not
		// fail every pull request, the one that fixes the file included: it
		// is warned about, and every line here counts as added.
		baseLines, err = docsources.ParseAllowedRemovals(ref+":"+allowedFile, baseRaw)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: the base's %s does not parse (%v); treating every line here as added\n", allowedFile, err)

			baseLines, baseBroken = nil, true
		}

		var added map[string]bool

		added, leftOver = docsources.AddedLines(lines, baseLines)
		accept = docsources.Acceptance{Keys: added}
	} else {
		var ignored []string

		accept, ignored = docsources.ParseAcceptance(os.Getenv("DOCS_ALLOW_REMOVALS"))
		for _, k := range ignored {
			fmt.Fprintf(os.Stderr, "warning: DOCS_ALLOW_REMOVALS: %q is not \"function <name>\" or \"tag <name>\"; ignored\n", k)
		}
	}

	return &removalAcceptance{ref: ref, file: allowedFile, from: acceptFrom, accept: accept, leftOver: leftOver, baseLines: baseLines, baseBroken: baseBroken}
}

func readBaseline(ref string, accept docsources.Acceptance, order []string) (map[string]string, []string) {
	status, committedRaw, readErr := committed(ref, sourcesFile)

	switch status {
	case baselinePresent:
	case baselineUnreadable:
		// The ref has the file but git could not read it: never "no
		// baseline", which DOCS_ALLOW_REMOVALS=1 would wave through.
		refuse(fmt.Sprintf("Could not read the baseline at %s: %v", ref, readErr),
			"A shallow or partial clone may lack it: fetch the commit, then rerun.")
	default:
		if !accept.All {
			why := map[baselineStatus]string{
				baselineAbsent: fmt.Sprintf("%s has no %s", ref, sourcesFile),
				baselineNoGit:  "git is not available here, or does not trust this checkout",
				baselineNoRef:  ref + " does not resolve to a commit",
			}[status]
			refuse(fmt.Sprintf("No baseline to compare the new entries with (%s), so a loss could not be seen.", why),
				"Commit generated_sources.txt with generated_docs.go (both are written together). To create it",
				"from nothing, rerun `make generate` with DOCS_ALLOW_REMOVALS=1 and review the generated_docs.go diff.")
		}
	}

	parsed, err := docsources.Parse(sourcesFile, committedRaw)
	committedSources, committedOrder := parsed.Entries, parsed.Order

	if err != nil {
		refuse(err.Error(), "Fix the committed file (a merge left it broken?), or regenerate from a good commit.")
	}

	if status == baselinePresent && len(committedSources) == 0 {
		refuse(fmt.Sprintf("The committed %s lists no entries: a baseline of nothing protects nothing.", sourcesFile),
			"Restore it from an earlier commit.")
	}

	if committedOrder == nil {
		committedOrder = order // a file from before it recorded one
	}

	return committedSources, committedOrder
}

func checkRemovals(sources map[string]string, order []string) {
	rules := readAcceptance(baselineRef())
	committedSources, committedOrder := readBaseline(rules.ref, rules.accept, order)

	removed := docsources.Removed(sources, committedSources)
	lostByKey, toRetained := docsources.FellBack(sources, committedSources, committedOrder)

	var accepted, refusedRemoved, refusedLost []string

	for _, k := range removed {
		if rules.accept.Accepts(k) {
			accepted = append(accepted, k+" (removed)")
		} else {
			refusedRemoved = append(refusedRemoved, k)
		}
	}

	var refusedLostKeys []string

	for k, move := range lostByKey {
		if rules.accept.Accepts(k) {
			accepted = append(accepted, move)
		} else {
			refusedLost = append(refusedLost, move)
			refusedLostKeys = append(refusedLostKeys, k)
		}
	}

	sort.Strings(refusedLostKeys)
	sort.Strings(accepted)
	sort.Strings(refusedLost)

	if len(accepted) > 0 {
		fmt.Fprintf(os.Stderr, "%s: accepting %d: %s\n", rules.from, len(accepted), strings.Join(accepted, ", "))
	}

	warnStale(rules, removed, lostByKey)

	if len(refusedRemoved)+len(refusedLost) > 0 {
		refuseLosses(rules, refusedRemoved, refusedLost, refusedLostKeys)
	}

	// Going ahead: now say which entries moved into docs/retained.
	for _, m := range toRetained {
		fmt.Fprintf(os.Stderr, "note: %s now comes from docs/retained; check its signature in the generated_docs.go diff\n", m)
	}
}

func warnStale(rules *removalAcceptance, removed []string, lostByKey map[string]string) {
	for _, k := range rules.leftOver {
		fmt.Fprintf(os.Stderr, "warning: %s still lists %q from an earlier pull request; it accepts nothing now, so clear it\n", rules.from, k)
	}

	named := make([]string, 0, len(rules.accept.Keys))
	for k := range rules.accept.Keys {
		named = append(named, k)
	}

	sort.Strings(named)

	var stale []string

	for _, k := range named {
		if !slices.Contains(removed, k) && lostByKey[k] == "" {
			stale = append(stale, k)
		}
	}
	// An entry new to the file that accepts nothing is a mistake (a typo, or
	// a removal since undone): refused, so it is not merged to sit there. One
	// the base's copy already lists, with only its line changed (a comment
	// tidied, say), is no new claim: it only warns. With the base's copy
	// unreadable there is no telling a new entry from an old one, so each
	// only warns, rather than block the pull request that fixes that copy.
	// Under DOCS_ALLOW_REMOVALS everything here only warns.
	var staleNew []string

	for _, k := range stale {
		if _, listed := rules.baseLines[k]; rules.file != "" && !rules.baseBroken && !listed {
			staleNew = append(staleNew, k)

			continue
		}

		fmt.Fprintf(os.Stderr, "warning: %s names %q, which this run neither removes nor moves\n", rules.from, k)
	}

	if len(staleNew) > 0 {
		reason := append([]string{rules.file + ": this pull request adds entries it neither removes nor moves:"}, staleNew...)
		refuse(append(reason, "", "Delete those lines, or check the name (\"function <name>\" or \"tag <name>\").")...)
	}
}

func refuseLosses(rules *removalAcceptance, refusedRemoved, refusedLost, refusedLostKeys []string) {
	var reason []string
	if len(refusedRemoved) > 0 {
		reason = append(reason, fmt.Sprintf("Committed entries missing from every doc source (%d):\n  %s\n",
			len(refusedRemoved), strings.Join(refusedRemoved, ", ")))
	}

	if len(refusedLost) > 0 {
		reason = append(reason, fmt.Sprintf("Entries falling back to a lower source, Adobe's cfdocs for Lucee's (%d):\n  %s\n",
			len(refusedLost), strings.Join(refusedLost, ", ")))
	}

	reason = append(reason,
		"So this build has none of the sources' other updates either. If a source failed to fetch,",
		"fix that. If upstream stopped publishing them, copy each entry into docs/retained/ (see its",
		"README).")

	for _, k := range slices.Concat(refusedRemoved, refusedLostKeys) {
		if slices.Contains(rules.leftOver, k) {
			reason = append(reason, fmt.Sprintf("%s is listed in %s, but its line is left over from an earlier pull request,", k, rules.file),
				"and a leftover line accepts nothing. To remove it again on purpose, change that line (a new # reason).")
		}
	}

	if rules.file != "" {
		// CI's comparison with what main held before (a pull request's
		// base, or the commit a push moved main from): the banner's HEAD
		// notes below are about the checkout, not this baseline.
		reason = append(reason,
			fmt.Sprintf("This compared with %s, what main held before this change, not HEAD: a local `make generate`", rules.ref),
			"can pass while this fails. To drop an entry on purpose, list it in "+rules.file+".")
	} else {
		reason = append(reason,
			"To accept a loss deliberately, rerun `make generate` with DOCS_ALLOW_REMOVALS set to the entries,",
			"comma-separated (DOCS_ALLOW_REMOVALS=\"function foo,tag bar\"), or to 1 for all.")
	}

	refuse(reason...)
}

func renderEntries(entries []Entry) []byte {
	// Both files are built in memory and written to temporary files first,
	// then renamed into place, so a failed write leaves both as they were
	// rather than one new and one old (the next run's baseline).
	out := &bytes.Buffer{}

	fmt.Fprintln(out, "// Code generated by cmd/docpipe/generate.go; DO NOT EDIT.")
	fmt.Fprintln(out, "")
	fmt.Fprintln(out, "package docs")
	fmt.Fprintln(out, "")
	fmt.Fprintln(out, "func builtinEntries() []Entry {")
	fmt.Fprintln(out, "\treturn []Entry{")

	for i := range entries {
		e := &entries[i]
		fmt.Fprintf(out, "\t\t{Name: %s, Description: %s, Syntax: %s, Member: %s, Script: %s, Returns: %s, Type: %s",
			goStr(e.Name), goStr(e.Description), goStr(e.Syntax), goStr(e.Member), goStr(e.Script), goStr(e.Returns), goStr(e.Type))

		if len(e.Params) > 0 {
			fmt.Fprintln(out, ", Params: []Param{")

			for j := range e.Params {
				p := &e.Params[j]

				vals := p.Values()
				if len(vals) > 0 {
					fmt.Fprintf(out, "\t\t\t{Name: %s, Description: %s, Type: %s, Required: %v, Values: []string{",
						goStr(p.Name), goStr(p.Description), goStr(p.Type), p.Required)

					for i, v := range vals {
						if i > 0 {
							fmt.Fprint(out, ", ")
						}

						fmt.Fprint(out, goStr(v))
					}

					fmt.Fprintln(out, "}},")
				} else {
					fmt.Fprintf(out, "\t\t\t{Name: %s, Description: %s, Type: %s, Required: %v},\n",
						goStr(p.Name), goStr(p.Description), goStr(p.Type), p.Required)
				}
			}

			fmt.Fprintln(out, "\t\t}},")
		} else {
			fmt.Fprintln(out, "},")
		}
	}

	fmt.Fprintln(out, "\t}")
	fmt.Fprintln(out, "}")

	// The member functions, in a list of their own so a source that records
	// none leaves the entries above as they were.
	fmt.Fprintln(out, "")
	fmt.Fprintln(out, "func builtinMembers() []Member {")
	fmt.Fprintln(out, "\treturn []Member{")

	for i := range entries {
		e := &entries[i]
		if e.Type != "function" || e.MemberDetails == nil || e.MemberDetails.Name == "" || e.MemberDetails.Type == "" {
			continue
		}

		fmt.Fprintf(out, "\t\t{Type: %s, Name: %s, Function: %s},\n",
			goStr(strings.ToLower(e.MemberDetails.Type)), goStr(e.MemberDetails.Name), goStr(e.Name))
	}

	fmt.Fprintln(out, "\t}")
	fmt.Fprintln(out, "}")

	return out.Bytes()
}

func renderManifest(sources map[string]string, order []string) []byte {
	keys := make([]string, 0, len(sources))
	for k := range sources {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	var sb strings.Builder
	sb.WriteString("# Generated by cmd/docpipe/generate.go; DO NOT EDIT. Which doc source each entry in\n")
	sb.WriteString("# generated_docs.go came from, so a regeneration can see Lucee's entry fall back to cfdocs'.\n")
	sb.WriteString(docsources.OrderPrefix + strings.Join(order, " ") + "\n")

	for _, k := range keys {
		sb.WriteString(k + "\t" + sources[k] + "\n")
	}

	return []byte(sb.String())
}

// clearStaleTemps runs under the same lock as every writer. No writer can
// survive its owning process, so leftovers need no age or owner heuristic.
func clearStaleTemps(paths ...string) {
	for _, p := range paths {
		for _, pattern := range []string{p + ".tmp", p + ".tmp.*", p + ".tmp-*", p + ".*.tmp"} {
			matches, _ := filepath.Glob(pattern)
			for _, name := range matches {
				_ = os.Remove(name)
			}
		}
	}
}

// generated is one file writeAll writes.
type generated struct {
	path string
	data []byte
}

// writeAll writes every file to a temporary beside it, and renames them into
// place, in the order given, only once all have been written. A full disk or
// a read-only file therefore leaves every file as it was, temporaries
// included. A rename failing part way can still split them: the next
// regeneration is unaffected (its baseline comes from HEAD, never the disk),
// but TestGeneratedSourcesMatchTheDocs fails on the mismatched pair until a
// regeneration rewrites both.
func writeAll(files []generated) error {
	var tmps []string
	defer func() {
		for _, tmp := range tmps {
			_ = os.Remove(tmp)
		}
	}()

	for _, f := range files {
		tmp, err := os.CreateTemp(filepath.Dir(f.path), filepath.Base(f.path)+".tmp-*")
		if err != nil {
			return err
		}

		tmps = append(tmps, tmp.Name())
		if err := tmp.Chmod(0o644); err != nil {
			_ = tmp.Close()

			return err
		}

		if _, err := tmp.Write(f.data); err != nil {
			_ = tmp.Close()

			return err
		}

		if err := tmp.Close(); err != nil {
			return err
		}
	}

	for i, f := range files {
		if err := os.Rename(tmps[i], f.path); err != nil {
			tmps = tmps[i:]

			return err
		}
	}

	tmps = nil

	return nil
}

func goStr(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}

	return string(b)
}
