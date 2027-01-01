package resolve

import (
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/fileuri"
	"github.com/cfmleditor/clif/internal/lex"
	cflog "github.com/cfmleditor/clif/internal/log"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
)

// An untyped argument holds what its callers pass. ContentBox's
// `createSite( required setup )` is called as `createSite( arguments.setup )`
// from a method whose own argument is a `SetupData`; `populateModule( module,
// config )` from code that holds a `Module`. Nothing in the function says so,
// and every `arguments.setup.x()` in it was "has no component ref".
//
// argumentFromCallers reads the answer from the workspace: every call of the
// function that is the function's own call (a bare call in its file or a
// subclass, or a call on a receiver that resolves to it), the argument's
// expression read from the tokens (so a call split over lines reads), and
// that expression typed as a receiver is — `new X()`, a variable or a dotted
// name, a single call. The argument has a type only when **every** caller that
// passes it gets one, and they are the alternatives; a caller whose receiver
// cannot be placed, or whose expression cannot be typed, leaves it untyped
// rather than guessed from the others. A caller that omits the argument says
// nothing about it. Callers the workspace does not hold (a test elsewhere,
// a dynamic invoke) are unseen: this is an inference from the code present.
//
// It runs only where the resolver was given the files to search
// (Resolver.InferArgsFiles), once its index is complete: a batch scan's, and
// the editor's once its workspace is indexed, which builds the caller index
// off the request path (PrepareCallerIndex) and keeps it current as files
// change (CallerFileChanged).

// callerIndex is, for each name followed by an open parenthesis anywhere in
// the files, the files it appears in.
type callerIndex struct {
	// mu guards byName. The index is shared between resolvers
	// (ShareCallerIndex gives one to every config's resolver), so the lock
	// is the index's own: each resolver's r.mu guarded it, and two
	// resolvers sorting and writing the map under two different locks is a
	// concurrent map write, which Go cannot recover from. The race detector
	// found it in the code map's build, which the editor runs in-process.
	mu sync.Mutex
	// byName is each name's files, as positions in paths. Every file is
	// listed under every name it calls, so storing each path's 16-byte
	// header per name held 38MB at an acmeweb scan's peak, against 19MB as
	// numbers.
	byName map[string][]uint32
	paths  []string
	ids    map[string]uint32
	// sorted are the names whose list byName holds in path order without
	// repeats: put so by the first ask for the name (callerFiles), and
	// cleared when a file is added under it. Only the names asked about are
	// sorted, a small part of an index of millions of entries.
	sorted map[string]bool
	// adds counts the files added. A sorted copy is kept only when nothing
	// was added while it was being sorted: a length cannot say so, since
	// another ask's compaction shrinks the list and an add grows it back.
	adds uint64
	// failed are the files whose names could not be read (forEachFile).
	// Each is listed as a caller of every name, so inference parses it and,
	// when that fails too, withholds rather than typing an argument from
	// the callers that were read.
	failed []string
	// prefetchMu/prefetchCond/prefetchActive track background parseCallers
	// worker goroutines so WaitPrefetch can drain them concurrently with new
	// parseCallers starts without hitting sync.WaitGroup's Add/Wait reuse race.
	prefetchMu     sync.Mutex
	prefetchCond   *sync.Cond
	prefetchActive int
}

func newCallerIndex() *callerIndex {
	idx := &callerIndex{byName: map[string][]uint32{}, ids: map[string]uint32{}, sorted: map[string]bool{}}
	idx.prefetchCond = sync.NewCond(&idx.prefetchMu)

	return idx
}

func (idx *callerIndex) prefetchAdd(n int) {
	idx.prefetchMu.Lock()
	idx.prefetchActive += n
	idx.prefetchMu.Unlock()
}

func (idx *callerIndex) prefetchDone() {
	idx.prefetchMu.Lock()

	idx.prefetchActive--
	if idx.prefetchActive == 0 && idx.prefetchCond != nil {
		idx.prefetchCond.Broadcast()
	}
	idx.prefetchMu.Unlock()
}

func (idx *callerIndex) prefetchWait() {
	idx.prefetchMu.Lock()
	if idx.prefetchCond == nil {
		idx.prefetchCond = sync.NewCond(&idx.prefetchMu)
	}

	for idx.prefetchActive > 0 {
		idx.prefetchCond.Wait()
	}
	idx.prefetchMu.Unlock()
}

// add lists path under each of names. The caller holds idx.mu, or is the
// only goroutine holding idx.
func (idx *callerIndex) add(path string, names map[string]bool) {
	id, ok := idx.ids[path]
	if !ok {
		id = uint32(len(idx.paths)) //nolint:gosec // a workspace has far fewer than 2^32 files
		idx.ids[path] = id
		idx.paths = append(idx.paths, path)
	}

	idx.adds++

	for name := range names {
		idx.byName[name] = append(idx.byName[name], id)

		// Nothing is sorted until something asks, which in a batch run is
		// after the index pass, so the pass does not pay for the delete.
		if len(idx.sorted) > 0 {
			delete(idx.sorted, name)
		}
	}
}

// addUnique records path under each of names without appending duplicate file
// IDs on repeated saves of an already-indexed file. The caller holds idx.mu.
func (idx *callerIndex) addUnique(path string, names map[string]bool) {
	id, ok := idx.ids[path]
	if !ok {
		id = uint32(len(idx.paths)) //nolint:gosec // a workspace has far fewer than 2^32 files
		idx.ids[path] = id
		idx.paths = append(idx.paths, path)
	}

	idx.adds++

	for name := range names {
		if ok && slices.Contains(idx.byName[name], id) {
			continue
		}

		idx.byName[name] = append(idx.byName[name], id)

		if len(idx.sorted) > 0 {
			delete(idx.sorted, name)
		}
	}
}

// files is name's files in path order, without repeats. The first ask for a
// name sorts it outside the lock, which every worker shares, and keeps the
// result unless a file was added under the name meanwhile; later asks copy it.
// A name never indexed adds no entry: inference asks about every prefix of a
// name (computedCallerKey).
func (idx *callerIndex) files(name string) []string {
	if files, done := idx.sortedFiles(name); done {
		return files
	}

	pending := idx.unsorted(name)
	pending.sort()
	idx.keep(name, pending)

	return pathsOf(pending.ids, pending.paths)
}

// sortedFiles is name's files when its list is already sorted.
func (idx *callerIndex) sortedFiles(name string) ([]string, bool) {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	if !idx.sorted[name] {
		return nil, false
	}

	return pathsOf(idx.byName[name], idx.paths), true
}

// pendingSort is a copy of a name's list taken to be sorted outside the lock,
// with the add count it was taken at.
type pendingSort struct {
	ids   []uint32
	paths []string
	adds  uint64
}

// unsorted copies name's list: add appends to the stored one under the lock.
func (idx *callerIndex) unsorted(name string) pendingSort {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	return pendingSort{ids: slices.Clone(idx.byName[name]), paths: idx.paths, adds: idx.adds}
}

func (p *pendingSort) sort() {
	slices.SortFunc(p.ids, func(a, b uint32) int { return strings.Compare(p.paths[a], p.paths[b]) })
	p.ids = slices.Compact(p.ids)
}

// keep stores p as name's sorted list, unless a file was added since p was
// copied or the name was never indexed.
func (idx *callerIndex) keep(name string, p pendingSort) {
	if len(p.ids) == 0 {
		return
	}

	idx.mu.Lock()
	defer idx.mu.Unlock()

	if idx.adds == p.adds {
		idx.byName[name] = p.ids
		idx.sorted[name] = true
	}
}

// pathsOf is the paths ids number.
func pathsOf(ids []uint32, paths []string) []string {
	files := make([]string, 0, len(ids))
	for _, id := range ids {
		files = append(files, paths[id])
	}

	return files
}

// IndexCallerFile adds the call-shaped names in content to the batch caller
// index while the unresolved scan already has the file bytes in hand. It
// avoids reading every workspace file again when the first untyped argument
// asks for its callers.
func (r *Resolver) IndexCallerFile(path, content string) {
	if len(r.InferArgsFiles) == 0 {
		return
	}

	seen := callerNames(content)

	r.mu.Lock()
	if r.callerIdx == nil {
		r.callerIdx = newCallerIndex()
	}

	idx := r.callerIdx
	r.mu.Unlock()

	idx.mu.Lock()
	idx.add(path, seen)
	idx.mu.Unlock()
}

// CallerFileChanged records the call-shaped names path now holds, read from
// disk, in a caller index already built: the editor's, whose files change
// under it. A file that stopped calling a name stays listed under it, which
// costs that name's inference one parse that finds no call. With no index yet
// it does nothing, rather than start one holding this file alone: the first
// inference builds the whole index from disk, this file included.
func (r *Resolver) CallerFileChanged(path string) {
	o := r.owner()
	if len(o.InferArgsFiles) == 0 {
		return
	}

	// A build in progress may have read the file before it changed: wait for
	// it, so the change is added to what it built rather than lost.
	o.callerBuild.Lock()
	defer o.callerBuild.Unlock()

	o.mu.RLock()
	idx := o.callerIdx
	o.mu.RUnlock()

	if idx == nil {
		return
	}

	text, err := o.readText(path)
	if err != nil {
		return
	}

	seen := callerNames(text)

	idx.mu.Lock()
	idx.addUnique(path, seen)
	idx.mu.Unlock()
}

func callerNames(content string) map[string]bool {
	seen := map[string]bool{}

	for open := strings.IndexByte(content, '('); open >= 0; {
		end := open
		for end > 0 && lex.IsRegexpSpace(content[end-1]) {
			end--
		}

		start := end
		for start > 0 && lex.IsIdent(content[start-1]) {
			start--
		}

		if start < end {
			addCallerName(seen, content[start:end])
		}

		next := open + 1

		rel := strings.IndexByte(content[next:], '(')
		if rel < 0 {
			break
		}

		open = next + rel
	}

	// A name ending a quoted string is recorded too, as quotedCallerKey:
	// createObject( "component", "a.Templates" ) and getInstance( "Templates" )
	// make an object without a `Templates(` for the scan above to see.
	for i := range len(content) {
		if c := content[i]; c != '"' && c != '\'' {
			continue
		}

		start := i
		for start > 0 && lex.IsIdent(content[start-1]) {
			start--
		}

		if start < i {
			addCallerName(seen, quotedCallerKey(content[start:i]))
		}
	}

	// So is the literal start of a quoted name computed after it,
	// as computedCallerKey: qb's Blueprint runs
	// invoke( getGrammar(), "compile#command.getType()#", … ), which names no
	// compileCreate for either scan above to see.
	for i := range len(content) {
		if content[i] != '#' {
			continue
		}

		start := i
		for start > 0 && lex.IsIdent(content[start-1]) {
			start--
		}

		if start < i && start > 0 && (content[start-1] == '"' || content[start-1] == '\'') {
			addCallerName(seen, computedCallerKey(content[start:i]))
		}
	}

	return seen
}

// computedCallerKey is the caller-index key for prefix starting a quoted
// string that goes on with an interpolation.
func computedCallerKey(prefix string) string { return "#" + prefix }

// quotedCallerKey is the caller-index key for name ending a quoted string.
func quotedCallerKey(name string) string { return "\"" + name }

func addCallerName(seen map[string]bool, name string) {
	const stackName = 128

	var folded [stackName]byte

	if len(name) > len(folded) {
		normalized := strings.ToLower(name)
		if !seen[normalized] {
			if normalized == name {
				normalized = strings.Clone(normalized)
			}

			seen[normalized] = true
		}

		return
	}

	changed := false

	for i := range len(name) {
		c := name[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
			changed = true
		}

		folded[i] = c
	}

	if !changed {
		if !seen[name] {
			seen[strings.Clone(name)] = true
		}

		return
	}

	if seen[string(folded[:len(name)])] {
		return
	}

	seen[string(folded[:len(name)])] = true
}

// owner is the resolver that holds the shared caches: a per-caller view
// delegates to the one it was made from.
func (r *Resolver) owner() *Resolver {
	if r.indexer != nil {
		return r.indexer
	}

	return r
}

func (r *Resolver) callerFiles(name string) []string {
	o := r.owner()

	o.mu.RLock()
	idx := o.callerIdx
	o.mu.RUnlock()

	if idx == nil {
		idx = o.buildCallerIndexOnce()
	}

	key := strings.ToLower(name)

	files := idx.files(key)

	// failed is set when the index is built and never written after.
	for _, f := range idx.failed {
		if !slices.Contains(files, f) {
			files = append(files, f)
		}
	}

	return files
}

// buildCallerIndexOnce builds the caller index unless another worker has, or
// is: without the lock every worker that asked before the first build finished
// read and scanned every file itself, and the code map's scan of acmeweb spent
// 95s of CPU (58% of the build) building the same index over and over.
func (r *Resolver) buildCallerIndexOnce() *callerIndex {
	r.callerBuild.Lock()
	defer r.callerBuild.Unlock()

	r.mu.RLock()
	idx := r.callerIdx
	r.mu.RUnlock()

	if idx != nil {
		return idx
	}

	return r.buildCallerIndex()
}

// PrepareCallerIndex builds the caller index now, when there is none, rather
// than in the first request that infers an argument: the editor calls it off
// the request path once its resolver is built. Unlike ShareCallerIndex it
// never replaces an index, so a change CallerFileChanged added stays.
func (r *Resolver) PrepareCallerIndex() {
	if o := r.owner(); len(o.InferArgsFiles) > 0 {
		o.buildCallerIndexOnce()
	}
}

// ShareCallerIndex builds one caller index over the files the resolvers search
// (their InferArgsFiles, which must be the same list), in parallel, and gives
// it to every one of them. A workspace of several configs has a resolver per
// config, and each built the same index from the same files: callerNames
// depends on a file's text alone. The returned function gives each resolver
// back the index it had, for a resolver that outlives the run (the editor's).
func ShareCallerIndex(rs []*Resolver) (restore func()) {
	if len(rs) == 0 || len(rs[0].InferArgsFiles) == 0 {
		return func() {}
	}

	files := rs[0].InferArgsFiles
	names := make([]map[string]bool, len(files))

	failed := forEachFile(files, func(i int, file string) {
		if text, err := rs[0].readText(file); err == nil {
			names[i] = callerNames(text)
		}
	})

	idx := newCallerIndex()
	idx.failed = failed

	for i, seen := range names {
		if seen != nil {
			idx.add(files[i], seen)
		}
	}

	prev := make([]*callerIndex, len(rs))

	for i, r := range rs {
		o := r.owner()

		o.mu.Lock()
		prev[i], o.callerIdx = o.callerIdx, idx
		o.mu.Unlock()
	}

	return func() {
		for i, r := range rs {
			o := r.owner()

			o.mu.Lock()
			if o.callerIdx == idx {
				// argCache holds answers read from idx, which this resolver
				// would not have given with its own.
				o.callerIdx, o.argCache = prev[i], nil
			}
			o.mu.Unlock()
		}
	}
}

// ShareCallerHomes tells every resolver which config's resolver governs a file,
// for a batch scan whose configs share one caller index (ShareEmptyCallerIndex).
// With the index shared, every config reads every config's callers, and each
// parsed them into a handler cache of its own: ContentBox's ten application
// configs parsed 478 caller files 1,441 times, and the scan took 68% longer
// than before the index was shared. A caller is now parsed under its own
// config, as the report reads it, once for every resolver that asks.
func ShareCallerHomes(rs []*Resolver, home func(path string) *Resolver) {
	for _, r := range rs {
		o := r.owner()

		o.mu.Lock()
		o.callerHome = home
		o.mu.Unlock()
	}
}

// callerParse is the parse of a file that calls a function whose argument is
// being typed: under the resolver of the config governing the file, in the view
// of its own application, when the run says which that is (ShareCallerHomes),
// and under r otherwise.
func (r *Resolver) callerParse(path string) *parser.ParseResult {
	o := r.owner()

	o.mu.RLock()
	home := o.callerHome
	o.mu.RUnlock()

	if home != nil {
		if q := home(path); q != nil {
			return q.forCaller(filepath.Dir(path)).recoveredHandlerParse(path)
		}
	}

	return r.recoveredHandlerParse(path)
}

// ShareEmptyCallerIndex gives every resolver one empty caller index, for a
// batch run that fills it as it indexes (IndexForBatch). A workspace of several
// configs indexes each file under its own config's resolver, and each resolver
// started an index of its own: a caller the other config indexed was never
// seen, so an argument explain typed from it (one resolver, one index) the
// scan reported as having no component ref. Callers are a property of the
// files, as ShareCallerIndex says, not of whose rules read them.
func ShareEmptyCallerIndex(rs []*Resolver) {
	idx := newCallerIndex()

	for _, r := range rs {
		o := r.owner()

		o.mu.Lock()
		o.callerIdx = idx
		o.mu.Unlock()
	}
}

func (r *Resolver) buildCallerIndex() *callerIndex {
	idx := newCallerIndex()

	for _, path := range r.InferArgsFiles {
		text, err := r.readText(path)
		if err != nil {
			continue
		}

		idx.add(path, callerNames(text))
	}

	r.mu.Lock()
	if r.callerIdx == nil {
		r.callerIdx = idx
	}

	idx = r.callerIdx
	r.mu.Unlock()

	return idx
}

// argumentFromCallers is the component(s) the untyped argument variable names
// holds, from its callers, or "".
func (r *Resolver) argumentFromCallers(variable, caller string, pr *parser.ParseResult, ctx lookupCtx) string {
	o := r.owner()
	if len(o.InferArgsFiles) == 0 || pr == nil || caller == "" || ctx.depth >= maxAssignedDepth {
		return ""
	}

	name := variable
	if rest, ok := strings.CutPrefix(strings.ToLower(variable), "arguments."); ok {
		name = variable[len(variable)-len(rest):]
	}

	if name == "" || strings.ContainsAny(name, ".[(") {
		return ""
	}

	fi := slices.IndexFunc(pr.Funcs, func(f parser.FunctionDef) bool { return strings.EqualFold(f.Name, caller) })
	if fi < 0 {
		return ""
	}

	fd := &pr.Funcs[fi]

	pos := slices.IndexFunc(fd.Arguments, func(a parser.Argument) bool { return strings.EqualFold(a.Name, name) })
	if pos < 0 {
		return ""
	}

	switch strings.ToLower(fd.Arguments[pos].Type) {
	case "", "any", "component", "object":
	default:
		return ""
	}

	// ctx.callers and r.mappingsKey are in the key: an answer worked out without
	// inference for the arguments its callers pass on, or under one application
	// view's mappings, is not the answer under another.
	key := r.mappingsKey + "\x00" + fileuri.Path(pr.URI) + "\x00" + strconv.Itoa(int(fd.Line)) + "\x00" + strings.ToLower(name) + "\x00" + strconv.Itoa(ctx.depth) + "\x00" + strconv.FormatBool(ctx.callers)

	o.mu.RLock()
	cached, ok := o.argCache[key]
	o.mu.RUnlock()

	if ok {
		return cached
	}

	reentry := markHandlerReentry()
	answer := r.inferArgument(fd, pos, fileuri.Path(pr.URI), ctx)

	if reentry.tainted() {
		return answer
	}

	o.mu.Lock()
	if o.argCache == nil || len(o.argCache) >= 8192 {
		o.argCache = map[string]string{}
	}

	o.argCache[key] = answer
	o.mu.Unlock()

	return answer
}

func (r *Resolver) inferArgument(fd *parser.FunctionDef, pos int, file string, ctx lookupCtx) string {
	if strings.EqualFold(fd.Name, "init") && strings.EqualFold(filepath.Ext(file), ".cfc") {
		return r.inferInitArgument(fd, pos, file, ctx)
	}

	files := r.candidateCallerFiles(fd.Name)
	if len(files) == 0 || exceedsCallerLimit(len(files), r.CallerInferenceLimits.MaxCandidateFiles) {
		return ""
	}

	inf := &argInference{
		r: r, fd: fd, pos: pos, file: file, ctx: ctx,
		argName: fd.Arguments[pos].Name,
		budget:  callerFileBudget{limit: r.CallerInferenceLimits.MaxCallerFiles},
	}

	// Files are read in the order their parses finish: the answer does not
	// depend on the order (every caller must agree, and the alternatives are
	// sorted), so the loop never waits on one slow parse while others are
	// ready, and stopping early stops the parsing. With limits configured it
	// does (a forwarded argument counts as a site until it is found to be
	// one), so then they are read in file order.
	next, stop := r.parseCallers(files)
	defer stop()

	for got, more := next(); more; got, more = next() {
		if got.pr == nil || !inf.fromCaller(got.path, got.pr) {
			return ""
		}
	}

	return inf.answer()
}

// candidateCallerFiles are the files that may call the function: those that
// name it, quote its name (invoke( "name" )), or compute a name with its start.
func (r *Resolver) candidateCallerFiles(name string) []string {
	files := r.callerFiles(name)
	files = append(files, r.callerFiles(quotedCallerKey(name))...)

	for n := 1; n <= len(name); n++ {
		files = append(files, r.callerFiles(computedCallerKey(name[:n]))...)
	}

	slices.Sort(files)

	return slices.Compact(files)
}

// argInference is what the callers of a function, read one file at a time, say
// an argument is.
type argInference struct {
	r       *Resolver
	fd      *parser.FunctionDef
	file    string
	argName string
	budget  callerFileBudget
	comps   []string
	ctx     lookupCtx
	pos     int
	sites   int
	dynamic bool
}

// fromCaller reads the calls to the function in one caller's parse. It is false
// when the answer is settled as none: a call that may pass the argument but is
// not understood, or a limit reached.
func (a *argInference) fromCaller(path string, hpr *parser.ParseResult) bool {
	r, fd := a.r, a.fd

	var tokens []parser.Token

	// Only a call to the function, or to invoke(), can pass it the
	// argument; and the directory is the file's, not the call's.
	calls := hpr.CallsNamed(fd.Name, "invoke")
	dir := filepath.Dir(path)

	for ci := range calls {
		call := &calls[ci]

		invoke := r.builtinInvoke(call, hpr, dir)
		if !invoke && !strings.EqualFold(call.FuncName, fd.Name) {
			continue
		}

		expr, passed, ours, known := r.callerArgument(call, hpr, path, fd, a.file, dir, a.pos, a.argName, a.ctx)

		if !ours {
			if known || !invoke && r.callerOmitsArgument(call, hpr, a.pos, a.argName) {
				continue
			}

			return false
		}

		if !a.budget.take(path) {
			return false
		}

		if tokens == nil {
			tokens = r.fileTokens(hpr)
		}

		if !invoke {
			expr, passed = callSiteArgument(tokens, call, a.pos, a.argName)
		}

		if !passed {
			continue
		}

		a.sites++
		if exceedsCallerLimit(a.sites, r.CallerInferenceLimits.MaxCallSites) {
			return false
		}

		comp, kind := r.callerArgumentAnswer(expr, call, hpr, dir, a.ctx)

		switch kind {
		case answerForwarded:
			a.sites--

			continue
		case answerDynamic:
			a.dynamic = true

			continue
		case answerNone:
			return false
		case answerTyped:
		}

		a.comps = r.appendArgumentComponents(a.comps, comp, dir)
	}

	return true
}

// answer is the component every caller passes, as alternatives when they
// differ, "$any" when one passes a dynamic value, and "" when none passed it.
func (a *argInference) answer() string {
	if a.sites == 0 {
		return ""
	}

	// A caller passing a dynamic value makes the argument one: whatever the
	// others pass, it can be that.
	if a.dynamic {
		return "$any"
	}

	slices.Sort(a.comps)

	return strings.Join(a.comps, "|")
}

// callerAnswer says how one caller's argument was read.
type callerAnswer int

const (
	answerTyped callerAnswer = iota
	answerForwarded
	answerDynamic
	answerNone
)

// callerArgumentAnswer is the component one call passes, or how it was left:
// forwarded (the caller's own argument, typed by its callers), dynamic, or not
// known.
func (r *Resolver) callerArgumentAnswer(expr []parser.Token, call *parser.CallSite, hpr *parser.ParseResult, dir string, ctx lookupCtx) (string, callerAnswer) {
	comp := r.argumentExprComponent(expr, call.Line, call.Caller, hpr, dir, ctx)

	switch {
	case comp != "":
		return comp, answerTyped
	case forwardedArg(expr):
		return "", answerForwarded
	case r.argumentExprIsDynamic(expr, call.Line, call.Caller, hpr, dir, ctx):
		return "", answerDynamic
	}

	return "", answerNone
}

// argumentExprIsDynamic reports whether a caller's argument expression is a
// dynamic value: a name typed `$any`, or a call on one.
func (r *Resolver) argumentExprIsDynamic(expr []parser.Token, line uint32, caller string, pr *parser.ParseResult, dir string, ctx lookupCtx) bool {
	expr = producerUnwrap(expr)
	if len(expr) == 0 {
		return false
	}

	next := lookupCtx{depth: ctx.depth + 1, callers: ctx.callers}

	if path := producerPath(expr); path != "" {
		comp, _ := r.receiverComponentD(strings.ReplaceAll(producerText(expr), " ", ""), line, caller, "", pr, dir, nil, next)

		return comp == "$any"
	}

	if r.elementArgument(expr, line, caller, pr, dir, next) == "$any" {
		return true
	}

	text := strings.ReplaceAll(strings.ReplaceAll(producerText(expr), " . ", "."), " (", "(")

	return r.typeCallExpr(text, line, caller, pr, dir, next, true) == "$any"
}

// appendArgumentComponents keeps the union of the proven caller alternatives.
func (r *Resolver) appendArgumentComponents(comps []string, comp, dir string) []string {
	for alt := range strings.SplitSeq(r.pathsOf(comp, dir), "|") {
		if !lex.ContainsFold(comps, alt) {
			comps = append(comps, alt)
		}
	}

	return comps
}

func (r *Resolver) callerArgument(call *parser.CallSite, pr *parser.ParseResult, path string, fd *parser.FunctionDef, file, dir string, pos int, name string, ctx lookupCtx) (expr []parser.Token, passed, ours, known bool) {
	if r.builtinInvoke(call, pr, dir) {
		return r.invokeArgument(call, pr, fd, pos, name, dir, ctx)
	}

	ours, known = r.callIsTo(call, pr, path, fd, file, dir, ctx)

	return nil, false, ours, known
}

// Byte identity prevents two calls on the same line from sharing the first
// call's arguments. A spanless ambiguous occurrence cannot supply evidence.
func callSiteArgument(tokens []parser.Token, call *parser.CallSite, pos int, name string) ([]parser.Token, bool) {
	selected := -1

	// The tokens are the file's in order, so the call's own are found by
	// search: walking every token of the file for each call was quadratic
	// in a file making thousands of calls. A call with a span is the token
	// at its offset; one without is among its line's.
	from := sort.Search(len(tokens), func(i int) bool { return int(tokens[i].Line) >= int(call.Line) })
	if call.HasSpan {
		from = sort.Search(len(tokens), func(i int) bool { return tokens[i].Offset >= int(call.StartByte) })
	}

	for i := from; i+1 < len(tokens); i++ {
		if call.HasSpan && tokens[i].Offset != int(call.StartByte) || !call.HasSpan && int(tokens[i].Line) != int(call.Line) {
			break
		}

		if tokens[i].Kind != parser.TokIdent || !strings.EqualFold(tokens[i].Value, call.FuncName) || tokens[i+1].Kind != parser.TokLParen {
			continue
		}

		if i > 0 && strings.EqualFold(tokens[i-1].Value, "function") {
			continue
		}

		if call.HasSpan {
			return callArgumentAt(tokens, i, pos, name)
		}

		if selected >= 0 {
			return nil, false
		}

		selected = i
	}

	if selected >= 0 {
		return callArgumentAt(tokens, selected, pos, name)
	}

	return nil, false
}

// callIsTo reports whether call, made in the file at path, is a call of fd:
// a bare or this./variables. call in fd's file or a component extending it, or
// a call on a receiver that resolves to a component whose function of that
// name is fd. known is false when the receiver cannot be placed at all, so
// the call may or may not be fd's.
func (r *Resolver) callIsTo(call *parser.CallSite, hpr *parser.ParseResult, path string, fd *parser.FunctionDef, file, dir string, ctx lookupCtx) (ours, known bool) {
	// The parse may already have placed the receiver, as canResolveCall reads
	// first: a chained call on what a factory returns
	// (`$.getBean( "userManager" ).update( … )`) or on `new X()`, whose
	// variable is untyped or empty.
	if comp := call.Component; comp != "" && !strings.HasPrefix(comp, "$") {
		if len(call.Chain) > 0 {
			if chained := r.chainFromComponent(comp, call.Chain, dir); chained != "" {
				return r.componentCallIs(chained, call.FuncName, fd, dir), true
			}

			return false, false
		}

		return r.componentCallIs(comp, call.FuncName, fd, dir), true
	}

	// A call chained on a bare or this/variables call is made on what that
	// chain returns: e.g. `getOrderService().addOrderItem( … )` or
	// `this.getOrderService().addOrderItem( … )`. Read as a call of the
	// caller's own function, it was never fd's.
	if len(call.Chain) > 0 && (call.Variable == "" || strings.EqualFold(call.Variable, "this") || strings.EqualFold(call.Variable, "variables") || call.OnThis()) {
		var comp string
		if call.OnThis() || strings.EqualFold(call.Variable, "this") || strings.EqualFold(call.Variable, "variables") {
			comp = r.chainFromComponent(path, call.Chain, dir)
		} else {
			comp = r.typeCallExpr(chainText(call.Chain), call.Line, call.Caller, hpr, dir, lookupCtx{depth: ctx.depth + 1, callers: ctx.callers}, false)
		}

		if comp != "" {
			return r.componentCallIs(comp, call.FuncName, fd, dir), true
		}

		return false, false
	}

	if call.Variable == "" || strings.EqualFold(call.Variable, "this") || strings.EqualFold(call.Variable, "variables") || call.OnThis() {
		return cfpath.SamePath(path, file) || r.descendsFrom(path, file), true
	}

	// super.f() is a call of an ancestor's f: fd's, when fd is in one.
	if strings.EqualFold(call.Variable, "super") {
		if len(call.Chain) > 0 {
			if comp := r.typeCallExpr("super."+chainText(call.Chain), call.Line, call.Caller, hpr, dir, lookupCtx{depth: ctx.depth + 1, callers: ctx.callers}, false); comp != "" {
				return r.componentCallIs(comp, call.FuncName, fd, dir), true
			}

			return false, false
		}

		return r.descendsFrom(path, file), true
	}

	comp, _ := r.receiverComponentD(call.Variable, call.Line, call.Caller, call.FuncName, hpr, dir, nil, lookupCtx{depth: ctx.depth + 1, callers: ctx.callers})

	// Then a componentResolver on the variable's name, as canResolveCall
	// tries next: the mura preset's `$` is a MuraScope, and `$.dspObjects()`
	// is the renderer's dspObjects, reached through the scope's
	// onMissingMethod, not a call of the utility function of that name.
	if comp == "" {
		comp, _ = parser.ResolveFromCallFull(call.Variable, r.Resolvers)
	}

	if comp == "" || strings.HasPrefix(comp, "$") {
		// A receiver that cannot hold fd's component is known not to call fd:
		// MessageDigest's md.update() is not a DAO's update().
		return false, r.cannotHold(call, hpr, fd)
	}

	if len(call.Chain) > 0 {
		if chained := r.chainFromComponent(comp, call.Chain, dir); chained != "" {
			return r.componentCallIs(chained, call.FuncName, fd, dir), true
		}

		return false, false
	}

	return r.componentCallIs(comp, call.FuncName, fd, dir), true
}

// chainFromComponent follows call.Chain starting from comp via FuncLookup.
func (r *Resolver) chainFromComponent(comp string, chain []string, baseDir string) string {
	lookup := r.FuncLookup(baseDir)

	for _, hop := range chain {
		if comp == "" || strings.HasPrefix(comp, "$") && !strings.HasPrefix(comp, "$builtin.") && !strings.HasPrefix(comp, familyPrefix) {
			return ""
		}

		if !strings.Contains(comp, "|") {
			comp = lookup(comp, hop)

			continue
		}

		var joined []string

		for alt := range strings.SplitSeq(comp, "|") {
			next := lookup(alt, hop)
			if next == "" {
				return ""
			}

			for part := range strings.SplitSeq(next, "|") {
				if !lex.ContainsFold(joined, part) {
					joined = append(joined, part)
				}
			}
		}

		comp = strings.Join(joined, "|")
	}

	if strings.HasPrefix(comp, "$") {
		return ""
	}

	return comp
}

// chainText is a call's Chain written out as the calls it records:
// getOrderService().getOrder( id ).
func chainText(chain []string) string {
	var b strings.Builder

	for i, hop := range chain {
		if i > 0 {
			b.WriteByte('.')
		}

		if expression, ok := parser.CallExpression(hop); ok {
			b.WriteString(expression)

			continue
		}

		if property, ok := parser.PropertyName(hop); ok {
			b.WriteString(property)

			continue
		}

		b.WriteString(parser.CallHopName(hop))
		b.WriteString("()")
	}

	return b.String()
}

// cannotHold reports whether the variable call is made on is, at the call, a
// local assigned something that cannot be fd's component: a Java object, or a
// component whose computed path names a file of another name — Mura's
// createObject("component","plugins.#dir#.plugin.plugin") is a plugin.cfc,
// unless a file of that name in the workspace extends fd's component.
func (r *Resolver) cannotHold(call *parser.CallSite, pr *parser.ParseResult, fd *parser.FunctionDef) bool {
	name := strings.TrimPrefix(strings.ToLower(call.Variable), "local.")
	if name == "" || strings.ContainsAny(name, ".[(") || pr == nil {
		return false
	}

	start := 0
	if scope, ok := enclosingScope(pr, call.Line); ok {
		start = scope.Start
	}

	rhs, ok := r.localAssignmentIn(pr, name, start, int(call.Line))
	if !ok {
		return false
	}

	rhs = strings.TrimSpace(rhs)
	if isJavaObject(rhs) {
		return true
	}

	m := computedComponent(rhs)
	if m == nil || !fd.URI.IsFile() {
		return false
	}

	file := fileuri.Path(fd.URI)
	if strings.EqualFold(m[1], strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))) || r.Index == nil {
		return false
	}

	for _, p := range r.Index.FindFilesByBasename(m[1]) {
		if r.descendsFrom(p, file) {
			return false
		}
	}

	return true
}

// componentCallIs reports whether funcName called on comp (or any of its
// alternatives) is fd.
func (r *Resolver) componentCallIs(comp, funcName string, fd *parser.FunctionDef, dir string) bool {
	for alt := range strings.SplitSeq(comp, "|") {
		if other := r.ResolveFunc(alt, funcName, dir); other != nil && fileuri.Path(other.URI) == fileuri.Path(fd.URI) && other.Line == fd.Line {
			return true
		}
	}

	return false
}

// callArgumentAt is callArgument for the call whose name is tokens[i].
func callArgumentAt(tokens []parser.Token, i, pos int, argName string) (expr []parser.Token, passed bool) {
	end := producerGroupEnd(tokens, i+1, parser.TokLParen, parser.TokRParen)
	if end < 0 {
		return nil, false
	}

	positional := 0
	forwards := false
	unknownCollection := false
	collection := ""

	for _, piece := range producerSplit(tokens[i+2 : end]) {
		if len(piece) > 2 && piece[0].Kind == parser.TokIdent && (piece[1].Kind == parser.TokEquals || piece[1].Kind == parser.TokColon) {
			if strings.EqualFold(piece[0].Value, argName) {
				return piece[2:], true
			}

			if strings.EqualFold(piece[0].Value, "argumentCollection") {
				switch {
				case len(piece) == 3 && strings.EqualFold(piece[2].Value, "arguments"):
					forwards = true
				case len(piece) == 3 && piece[2].Kind == parser.TokIdent:
					collection = piece[2].Value
				default:
					unknownCollection = true
				}
			}

			continue
		}

		if positional == pos {
			return piece, len(piece) > 0
		}

		positional++
	}

	// `f( argumentCollection = arguments )` hands over the caller's own
	// arguments: Mura's contentRenderer sets `arguments.renderer = this` and
	// forwards to its utility's dspObject( renderer ). What the caller's
	// arguments.name holds is the argument.
	if unknownCollection {
		return nil, true
	}

	// A struct the caller built a key at a time: what the key was written.
	if collection != "" {
		expr, passed, ok := localCollectionArgument(tokens, i, collection, argName)
		if !ok {
			return nil, true
		}

		return expr, passed
	}

	if forwards {
		line := tokens[i].Line

		return []parser.Token{
			{Kind: parser.TokIdent, Value: "arguments", Line: line, Offset: forwardedOffset},
			{Kind: parser.TokDot, Value: ".", Line: line, Offset: forwardedOffset},
			{Kind: parser.TokIdent, Value: argName, Line: line, Offset: forwardedOffset},
		}, true
	}

	return nil, false
}

// forwardedOffset marks the tokens callArgumentAt makes for a forwarded
// argument; no real token has a negative offset.
const forwardedOffset = -1

// forwardedArg reports whether expr is a forwarded argument. One that cannot
// be typed is skipped, as a call that does not pass the argument always was:
// cfwheels' SpyTenantMigrator forwards its own untyped migrator to super.
func forwardedArg(expr []parser.Token) bool {
	return len(expr) > 0 && expr[0].Offset == forwardedOffset
}

// argumentExprComponent types the expression a caller passes: `new X( … )`, a
// variable or dotted name, or one call. "" for anything else.
func (r *Resolver) argumentExprComponent(expr []parser.Token, line uint32, caller string, pr *parser.ParseResult, dir string, ctx lookupCtx) string {
	comp := r.argumentExprComponentSource(expr, line, caller, pr, dir, ctx)
	// A parser fallback can retain an interpolated constructor path. It is
	// runtime evidence, not a literal component supplied by a caller.
	if parser.IsRuntimePath(comp) {
		return ""
	}

	return comp
}

func (r *Resolver) argumentExprComponentSource(expr []parser.Token, line uint32, caller string, pr *parser.ParseResult, dir string, ctx lookupCtx) string {
	expr = producerUnwrap(expr)
	if len(expr) == 0 {
		return ""
	}

	next := lookupCtx{depth: ctx.depth + 1, callers: ctx.callers}

	// `this` is the calling component, or any component extending it: Mura's
	// contentRenderer hands itself to its utility, and a theme's renderer
	// extends it.
	if len(expr) == 1 && strings.EqualFold(expr[0].Value, "this") {
		if pr.URI.IsFile() && strings.EqualFold(filepath.Ext(fileuri.Path(pr.URI)), ".cfc") {
			return r.withSubclasses(fileuri.Path(pr.URI))
		}

		return ""
	}

	if path := producerPath(expr); path != "" {
		name := strings.ReplaceAll(producerText(expr), " ", "")

		comp, _ := r.receiverComponentD(name, line, caller, "", pr, dir, nil, next)
		if comp == "" {
			// The variable of a loop around the call holds the loop's elements:
			// `for ( var e in found ) { save( e ); }` passes what found holds.
			// depth=1 prevents re-entering caller-based argument inference from
			// inside a loop collection expression.
			comp = r.loopElementD(&parser.CallSite{Variable: name, Line: line}, pr, dir, nil, 1)
		}

		if comp == "" {
			// A configured resolver types a name too (prc.oCurrentSite).
			comp, _, _ = parser.ResolveFromCallMatch(name, r.Resolvers)
		}

		if comp == "" {
			// An argument the caller passes on is typed by its own callers.
			comp = r.argumentFromCallers(name, caller, pr, next)
		}

		if comp == "" {
			comp = r.argumentAliasComponent(name, line, caller, pr, dir, next)
		}

		if comp == "" || strings.HasPrefix(comp, "$") {
			return ""
		}

		return comp
	}

	text := strings.ReplaceAll(strings.ReplaceAll(producerText(expr), " . ", "."), " (", "(")

	// A construction is the component only when it is the whole expression,
	// or has init() on it: `new Repo().one()` passes what one() returns, and
	// was typed as a Repo.
	if strings.EqualFold(expr[0].Value, "new") {
		dotted := createdOnly(text)
		if dotted == "" {
			return r.constructionChain(expr, dir)
		}

		if p := r.ComponentPath(dotted, dir); p != "" {
			return p
		}

		return dotted
	}

	// An element read, `found[ 1 ]` or `rows[ i ]`, is an element of the
	// collection it indexes, as the same read assigned to a variable is.
	if isExactKeyedRead(text) {
		start := 0
		if scope, ok := enclosingScope(pr, line); ok {
			start = scope.Start
		}

		if comp := r.elementOf(text, int(line), start, caller, pr, dir, next.depth, ""); comp != "" && !strings.HasPrefix(comp, "$") {
			return comp
		}
	}

	// An element read passes what that element was written, as a call on it
	// is made on what it was written (elementHeld).
	if comp := r.elementArgument(expr, line, caller, pr, dir, next); comp != "" || isExactKeyedRead(text) {
		if strings.HasPrefix(comp, "$") {
			return ""
		}

		return comp
	}

	return r.typeCallExpr(text, line, caller, pr, dir, next, false)
}

// constructionChain is what a chain of calls on a construction returns:
// `new Repo().one()` is what Repo's one() returns, each later call on what the
// one before it returns. "" when the chain is not that shape or a hop returns
// no component.
func (r *Resolver) constructionChain(expr []parser.Token, dir string) string {
	open := slices.IndexFunc(expr, func(t parser.Token) bool { return t.Kind == parser.TokLParen })
	if open < 2 {
		return ""
	}

	closing := matchingParen(expr, open)
	if closing < 0 || closing+1 >= len(expr) || expr[closing+1].Kind != parser.TokDot {
		return ""
	}

	comp := r.ComponentPath(strings.ReplaceAll(producerText(expr[1:open]), " ", ""), dir)
	if comp == "" {
		return ""
	}

	// The chain past the construction, read as calls on a receiver.
	rest := strings.ReplaceAll(strings.ReplaceAll(producerText(expr[closing+1:]), " . ", "."), " (", "(")

	_, calls, ok := callChain("x" + rest)
	if !ok {
		return ""
	}

	lookup := r.FuncLookup(dir)

	for _, c := range calls {
		if comp == "" || strings.HasPrefix(comp, "$") {
			return ""
		}

		comp = hopReturns(lookup, comp, c, false)
	}

	if strings.HasPrefix(comp, "$") {
		return ""
	}

	return comp
}

// argumentAliasComponent follows a plain local passed by a caller to the last
// straight-line assignment before that call. Equal lexical brace paths and
// the absence of unbraced controls are required; exhausted scans withhold
// inference. An assignment after the call is excluded by the bounded lookup.
func (r *Resolver) argumentAliasComponent(name string, line uint32, caller string, pr *parser.ParseResult, dir string, ctx lookupCtx) string {
	if pr == nil || ctx.depth >= maxAssignedDepth {
		return ""
	}

	lower := strings.ToLower(name)

	lower = strings.TrimPrefix(lower, "local.")
	if lower == "" || strings.Contains(lower, ".") || isScopeWord(lower) {
		return ""
	}

	start := 0
	if scope, ok := enclosingScope(pr, line); ok {
		start = scope.Start
	}

	rhs, assignedLine, ok := r.localAssignmentAt(pr, lower, start, int(line))
	if !ok || strings.EqualFold(strings.TrimSpace(rhs), name) {
		return ""
	}

	assignedPath, assignedOK := producerBlockPath(pr.Content, start, assignedLine)
	callPath, callOK := producerBlockPath(pr.Content, start, int(line))

	if !assignedOK || !callOK || !slices.Equal(assignedPath, callPath) {
		return ""
	}

	return r.argumentExprComponent(producerTokens(rhs), conv.Uint32(assignedLine), caller, pr, dir, ctx)
}

// producerBlockPath scans only from the enclosing function's first line to
// the target line, so the token budget is spent on the function rather than
// on whatever precedes it in the file. Offsets are relative to that start,
// which is shared by every path compared against this one.
func producerBlockPath(content string, start, line int) ([]int, bool) {
	tokens := producerTokens(sourceText(content, start, line))
	if tokens == nil {
		return nil, false
	}

	var path []int

	for i, token := range tokens {
		if producerUnbracedControl(tokens, i) {
			return nil, false
		}

		switch token.Kind {
		case parser.TokLBrace:
			path = append(path, token.Offset)
		case parser.TokRBrace:
			if len(path) > 0 {
				path = path[:len(path)-1]
			}
		default:
		}
	}

	return path, true
}

// Brace paths cannot distinguish a conditional single statement from an
// unconditional one. Conservatively reject such controls earlier in the
// enclosing function, rather than claim that their assignments reach the call.
func producerUnbracedControl(tokens []parser.Token, i int) bool {
	if tokens[i].Kind != parser.TokIdent {
		return false
	}

	next := i + 1
	switch strings.ToLower(tokens[i].Value) {
	case "if", "for", "while", "switch", "catch":
		if next >= len(tokens) || tokens[next].Kind != parser.TokLParen {
			return true
		}

		end := producerGroupEnd(tokens, next, parser.TokLParen, parser.TokRParen)
		if end < 0 {
			return true
		}

		next = end + 1
	case "else":
		if next < len(tokens) && strings.EqualFold(tokens[next].Value, "if") {
			return false
		}
	case "do", "try", "finally":
	default:
		return false
	}

	return next >= len(tokens) || tokens[next].Kind != parser.TokLBrace
}

// A nonpositive configured limit preserves the default unlimited search.
func exceedsCallerLimit(count, limit int) bool { return limit > 0 && count > limit }

// Calls are visited file by file; count each resolved owner file once.
type callerFileBudget struct {
	last         string
	files, limit int
}

func (b *callerFileBudget) take(file string) bool {
	if b.last != file {
		b.last = file
		b.files++
	}

	return !exceedsCallerLimit(b.files, b.limit)
}

// An unknown receiver cannot supply a type for an argument a complete call
// demonstrably omits. Require exact byte identity and balanced call syntax;
// opaque argumentCollection still counts as supplying the argument.
func (r *Resolver) callerOmitsArgument(call *parser.CallSite, pr *parser.ParseResult, pos int, name string) bool {
	if !call.HasSpan {
		return false
	}

	tokens := r.fileTokens(pr)
	for i := 0; i+1 < len(tokens); i++ {
		if tokens[i].Offset != int(call.StartByte) || tokens[i].Kind != parser.TokIdent || !strings.EqualFold(tokens[i].Value, call.FuncName) || tokens[i+1].Kind != parser.TokLParen {
			continue
		}

		if producerGroupEnd(tokens, i+1, parser.TokLParen, parser.TokRParen) < 0 {
			return false
		}

		_, passed := callArgumentAt(tokens, i, pos, name)

		return !passed
	}

	return false
}

// fileTokens is pr's tokens, read once and shared by everything that walks a
// whole file's tokens: caller inference and the closure, loop and guard
// spans, which each tokenized the file again (half of an acmeweb scan's
// allocation). It shares only lexical work, never inferred types.
func (r *Resolver) fileTokens(pr *parser.ParseResult) []parser.Token {
	// The text's one entry (rawTokens), shared with every other whole-file
	// reader: this kept a cache of its own by path, and the same file was
	// tokenized again for each.
	return rawTokens(pr.Content)
}

// parsedFile is one candidate file's parse, as parseCallers hands it over.
type parsedFile struct {
	path string
	pr   *parser.ParseResult
}

// WaitPrefetch waits for any background caller-parse prefetch workers started
// on this resolver's caller index to finish. Pending.Settle calls it before
// reading declaration counts so no detached worker is still lazily indexing
// components into r.Index.
func (r *Resolver) WaitPrefetch() {
	if r == nil {
		return
	}

	o := r.owner()

	o.mu.RLock()
	idx := o.callerIdx
	o.mu.RUnlock()

	if idx != nil {
		idx.prefetchWait()
	}
}

// parseCallers hands over each file's parse through next, false when there
// are no more; stop ends the parsing of files not yet started.
//
// Inferring an argument parses every file calling its function, and serially
// that was a chain one goroutine walked while the rest of the scan's workers
// sat idle (wheelstest's two runners took 6s each). A whole-list prefetch
// then parsed every candidate before the first was read, though the loop
// usually stops early: run() is in 675 files of cfwheels' CLI, and its loop
// stops at the fifth. So the files are parsed on prefetchWorkers goroutines
// and handed over as each finishes, one worker per file so none is parsed
// twice for the loop. They are parsed in order, inline, where that costs
// nothing or the order matters: one file, every file already parsed, or
// caller-inference limits configured.
func (r *Resolver) parseCallers(files []string) (next func() (parsedFile, bool), stop func()) {
	limits := r.CallerInferenceLimits
	if len(files) < 2 || limits.MaxCallSites > 0 || limits.MaxCallerFiles > 0 || inHandlerParse() || r.allParsed(files) {
		i := 0

		return func() (parsedFile, bool) {
			if i >= len(files) {
				return parsedFile{}, false
			}

			path := files[i]
			i++

			return parsedFile{path: path, pr: r.callerParse(path)}, true
		}, func() {}
	}

	// The parses handed over but not yet read are bounded: buffered for every
	// file, the workers ran ahead of the loop and each scan worker inferring an
	// argument held every candidate's parse at once, about a third of the live
	// heap at an acmeweb code map's peak. A worker waits for the loop to read, or
	// gives up when it stops.
	out := make(chan parsedFile, prefetchWorkers)
	work := make(chan string)
	done := make(chan struct{})

	o := r.owner()
	o.mu.RLock()
	idx := o.callerIdx
	o.mu.RUnlock()

	workers := min(len(files), prefetchWorkers)
	if idx != nil {
		idx.prefetchAdd(workers)
	}

	var wg sync.WaitGroup

	for range workers {
		wg.Go(func() {
			if idx != nil {
				defer idx.prefetchDone()
			}

			for path := range work {
				select {
				case out <- parsedFile{path: path, pr: r.callerParse(path)}:
				case <-done:
					return
				}
			}
		})
	}

	go func() {
		defer close(work)

		for _, path := range files {
			select {
			case work <- path:
			case <-done:
				return
			}
		}
	}()

	go func() {
		wg.Wait()
		close(out)
	}()

	var once sync.Once

	return func() (parsedFile, bool) {
		got, ok := <-out

		return got, ok
	}, func() { once.Do(func() { close(done) }) }
}

// allParsed reports whether handlerParse already holds every file.
func (r *Resolver) allParsed(files []string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()

	for _, path := range files {
		if _, ok := r.handlerCache[pathKey(path)]; !ok {
			return false
		}
	}

	return true
}

// recoveredHandlerParse is handlerParse, with a panic in it recorded and read
// as no parse, which the inference loop takes as "cannot infer". The parse may
// run on a worker goroutine, where nothing the scan recovers on its own would
// catch it and one bad caller file would end the process.
func (r *Resolver) recoveredHandlerParse(path string) (pr *parser.ParseResult) {
	defer func() {
		if rec := recover(); rec != nil {
			cflog.Recovered(nil, "caller parse panic", rec, cflog.String("file", path))

			pr = nil
		}
	}()

	return r.handlerParse(path)
}

// prefetchWorkers bounds parseCallers per inference: nested inferences parse
// too, and the scan is already running a worker per core.
const prefetchWorkers = 4
