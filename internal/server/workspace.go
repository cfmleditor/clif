package server

import (
	"errors"
	"io/fs"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/lint"
	cflog "github.com/cfmleditor/clif/internal/log"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/vfs"
	"go.lsp.dev/uri"
)

// workspaceCFCFiles are the components an indexing run reads, and where the list
// came from: the config's globs when it has them, else the workspace folders,
// else the editor's own roots.
func (s *Server) workspaceCFCFiles() (files []string, source string) {
	if len(s.WorkspaceFolders) == 0 {
		for _, root := range s.editorRoots() {
			files = append(files, s.collectCFCFiles(root)...)
		}

		return files, "editorRoots"
	}

	if len(s.IndexGlobs) > 0 {
		for _, g := range s.IndexGlobs {
			for _, f := range expandGlob(g) {
				if cfpath.IsCFCFile(f) {
					files = append(files, f)
				}
			}
		}

		return files, "globs"
	}

	for _, folder := range s.WorkspaceFolders {
		files = append(files, s.collectCFCFiles(folder)...)
	}

	return files, "workspaceFolders"
}

// parseForIndex reads and parses one file for the index. ok is false for a file
// the editor has open (its buffer is the editor's to report), one that cannot
// be read, and one that is not text.
func (s *Server) parseForIndex(f string) (pr *parser.ParseResult, stamp index.DiskStamp, ok bool) {
	fileURI := uri.File(f)
	if _, open := s.getDocument(fileURI); open {
		return nil, stamp, false
	}

	stamp = s.diskStamp(f)

	content, err := vfs.ReadString(s.FS, f)
	if err != nil {
		return nil, stamp, false
	}

	content, isText := cfpath.AsTextString(content)
	if !isText {
		return nil, stamp, false
	}

	return s.parseContentForIndex(fileURI, content), stamp, true
}

func (s *Server) indexWorkspace() {
	s.indexWorkspaceWithMode(true)
}

func (s *Server) indexWorkspaceInitial() {
	s.indexWorkspaceWithMode(false)
}

// indexWorkspaceWithMode indexes the workspace, one run at a time. A re-index
// asked for while one is running follows it, since the running one may have
// read the files already: it used to be dropped.
func (s *Server) indexWorkspaceWithMode(force bool) {
	if force {
		s.reindexAgain.Store(true)
	}

	for s.indexing.CompareAndSwap(false, true) {
		force = s.reindexAgain.Swap(false) || force

		func() {
			defer s.indexing.Store(false)

			s.indexWorkspaceOnce(force)
		}()

		if !s.reindexAgain.Load() {
			return
		}
	}
}

func (s *Server) indexWorkspaceOnce(force bool) {
	if s.closed.Load() {
		return
	}

	if s.sharedIndex {
		defer s.index.LockIndexScan()()

		if s.closed.Load() {
			return
		}
	}

	defer indexingGC()()

	files, source := s.workspaceCFCFiles()

	// A session joining an index others filled reads what is new to it, or has
	// changed since: whoever kept the index may not have been told of a change
	// (an MCP client watches no files).
	reuse := !force && s.sharedIndex
	if reuse {
		all := len(files)

		s.forgetDeletedFiles(files)

		files = slices.DeleteFunc(slices.Clone(files), func(f string) bool {
			return s.index.HasFile(uri.File(f)) && s.unchangedOnDisk(f)
		})

		if all > 0 && len(files) == 0 {
			s.indexTemplates(reuse)

			if s.closed.Load() {
				return
			}

			s.workspaceIndexed.Store(true)
			s.scheduleRefresh()
			s.log.Info("reusing shared workspace index", cflog.String("source", source), cflog.Int("totalFiles", all))

			return
		}
	}

	// Before the first parse: a change during the run is then seen as one.
	s.recordIndexedRules()

	total := len(files)
	s.log.Info("indexing workspace", cflog.String("source", source), cflog.Int("totalFiles", total), cflog.Any("paths", s.WorkspaceFolders))

	indexStart := time.Now()

	type parseResult struct {
		fileURI uri.URI
		pr      *parser.ParseResult
		stamp   index.DiskStamp
		file    string
	}

	results := make(chan parseResult, 64)

	// Progress counts files read, whether or not they index: the total is
	// every file the scan will read.
	var parsed atomic.Int64

	progressDone := make(chan struct{})
	progressStopped := make(chan struct{})

	var stopProgressOnce sync.Once

	stopProgress := func() {
		stopProgressOnce.Do(func() {
			close(progressDone)
			<-progressStopped
		})
	}

	go func() {
		defer close(progressStopped)
		defer func() {
			if r := recover(); r != nil {
				cflog.Recovered(s.log, "panic in index progress", r)
			}
		}()

		s.indexProgress(total, &parsed, progressDone)
	}()

	defer stopProgress()

	// Start consumer first (prevents deadlock when channel fills)
	var indexWg sync.WaitGroup

	indexWg.Add(1)

	indexed := 0

	go func() {
		defer indexWg.Done()

		for r := range results {
			if s.applyIndexResultRecovered(r.fileURI, r.file, r.pr, r.stamp) {
				indexed++
			}
		}
	}()

	// Parallel read + parse
	var wg sync.WaitGroup

	sem := make(chan struct{}, 8)

	for _, f := range files {
		if s.closed.Load() {
			break
		}

		wg.Add(1)

		sem <- struct{}{}

		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			defer func() {
				if r := recover(); r != nil {
					cflog.Recovered(s.log, "panic during indexing", r, cflog.String("file", f))
				}
			}()

			if s.closed.Load() {
				return
			}

			pr, stamp, ok := s.parseForIndex(f)

			parsed.Add(1)

			if !ok {
				return
			}

			results <- parseResult{fileURI: uri.File(f), pr: pr, stamp: stamp, file: f}
		}()
	}

	wg.Wait()
	close(results)
	indexWg.Wait()

	if s.closed.Load() {
		stopProgress()

		return
	}

	s.indexTemplates(reuse)
	stopProgress()

	if s.closed.Load() {
		return
	}

	s.finishIndexWorkspace(indexed, total, indexStart)
}

func (s *Server) finishIndexWorkspace(indexed, total int, indexStart time.Time) {
	// Hand the scan's working memory back to the operating system.
	//
	// Indexing is a burst: every worker holds a file's text and its parse result,
	// and the heap the runtime grows to accommodate that is many times what the
	// index keeps. Go's scavenger returns it eventually and unhurriedly, so
	// without this the process sits at its indexing peak for a long time
	// afterwards — which for a daemon means the resident size a user sees is the
	// cost of a step it finished minutes ago.
	//
	// It forces a collection, so it belongs exactly here: once, at the end of a
	// phase that has just finished, and never on a path serving a request.
	var before runtime.MemStats

	runtime.ReadMemStats(&before)
	debug.FreeOSMemory()

	var after runtime.MemStats

	runtime.ReadMemStats(&after)

	s.workspaceIndexed.Store(true)

	// What the editor was given while the index was filling (inlay hints,
	// semantic tokens, code lenses) is asked for again.
	s.scheduleRefresh()

	s.log.Info("indexing complete",
		cflog.Int("files", indexed), cflog.Int("total", total),
		cflog.Duration("dur", time.Since(indexStart)),
		cflog.String("heapInUse", mb(after.HeapAlloc)),
		cflog.String("heapReserved", mb(after.HeapSys-after.HeapReleased)),
		cflog.String("returnedToOS", mb(sub(after.HeapReleased, before.HeapReleased))))
}

// sub is a-b without wrapping.
//
// HeapReleased can go down between two reads: the runtime counts pages it has
// handed back, and it takes them again when the heap next grows. An unguarded
// subtraction of two uint64s then prints 17592186044416MB, which is what this
// log line did the first time the number went the other way.
func sub(a, b uint64) uint64 {
	if a < b {
		return 0
	}

	return a - b
}

// mb formats a byte count for a log line.
func mb(b uint64) string {
	return strconv.FormatFloat(float64(b)/(1<<20), 'f', 1, 64) + "MB"
}

// indexTemplates walks the workspace once for both `.cfm`/`.cfc` include edges
// (IMPLICIT_SCOPE) and caller inference (every CFML file may call a function
// with an untyped argument). With reuse, only the files whose includes the
// index does not hold as they stand are read.
func (s *Server) indexTemplates(reuse bool) {
	if s.closed.Load() {
		return
	}

	files := cfpath.CollectCFML(s.FS, s.searchRoots())
	read := files

	if reuse {
		s.forgetDeletedTemplates(files)

		read = slices.DeleteFunc(slices.Clone(files), func(f string) bool {
			// An indexed component's includes came with its parse.
			if cfpath.IsCFCFile(f) {
				return s.index.HasFile(uri.File(f))
			}

			return s.unchangedOnDisk(f)
		})
	}

	stamps := map[string]index.DiskStamp{}

	if s.sharedIndex {
		for _, f := range read {
			if !cfpath.IsCFCFile(f) {
				stamps[f] = s.diskStamp(f)
			}
		}
	}

	if s.closed.Load() {
		return
	}

	// Building the resolver reads files of its own; it can wait until asked for.
	if len(read) > 0 {
		lint.IndexIncludesFiles(s.getResolver(), read)
	}

	for f, stamp := range stamps {
		s.index.SetDiskStamp(uri.File(f), stamp)
	}

	if s.closed.Load() {
		return
	}

	s.enableCallerInference(files)
}

// diskStamp is the version of the file at path, zero when it cannot be had.
func (s *Server) diskStamp(path string) index.DiskStamp {
	info, err := s.FS.Stat(path)
	if err != nil {
		return index.DiskStamp{}
	}

	return index.StampOf(info)
}

// unchangedOnDisk reports whether the index last read the file at path as it
// stands now.
func (s *Server) unchangedOnDisk(path string) bool {
	stamp := s.diskStamp(path)

	return stamp != index.DiskStamp{} && s.index.DiskStampOf(uri.File(path)) == stamp
}

// forgetDeletedFiles drops the components the index read from files that have
// gone, given the ones that are there.
func (s *Server) forgetDeletedFiles(present []string) {
	here := make(map[string]bool, len(present))
	for _, f := range present {
		here[f] = true
	}

	for _, u := range s.index.ComponentFiles() {
		path := cfpath.FromURI(string(u))
		if here[path] || s.index.DiskStampOf(u) == (index.DiskStamp{}) {
			continue
		}

		if _, err := s.FS.Stat(path); errors.Is(err, fs.ErrNotExist) {
			s.index.RemoveFile(u)
		}
	}
}

// forgetDeletedTemplates drops non-component files (such as `.cfm` templates)
// whose include edges and disk stamps remain in a shared index after the file
// was deleted on disk.
func (s *Server) forgetDeletedTemplates(present []string) {
	here := make(map[string]bool, len(present))
	for _, f := range present {
		here[f] = true
	}

	for _, u := range s.index.DiskStampFiles() {
		path := cfpath.FromURI(string(u))
		if cfpath.IsCFCFile(path) || here[path] {
			continue
		}

		if _, err := s.FS.Stat(path); errors.Is(err, fs.ErrNotExist) {
			s.index.RemoveFile(u)
		}
	}
}

// applyIndexResult writes one parsed file into the index: its signatures and
// component refs, its this-scoped vars, and its ORM entity registration when
// the component is persistent: all in one write (Index.IndexParsedFile).
//
// This is the single definition of "what indexing a file means", called by the
// startup walk (indexWorkspace, indexRoot) and by the watched-file handler. It
// was previously written out at each of those sites, which is the shape that
// lets a later hop be added to one and forgotten at the others — a file picked
// up by a watcher would then be indexed differently from the identical file
// that happened to exist at startup.
func (s *Server) applyIndexResult(fileURI uri.URI, pr *parser.ParseResult, stamp index.DiskStamp) {
	// Keep this recoverable without relying on a Windows access violation.
	if pr == nil {
		panic("nil index parse result")
	}

	// Written in one step (Index.IndexParsedFile): a reader must not find the
	// file's functions without its this-scoped variables, extends or includes.
	//
	// Extends and delegates are written from the parse, since a lookup that
	// finds them forgotten reads and fully parses the component, and each of
	// those writes cleared the lookup cache: opening a large file paid for
	// hundreds. A shallow parse reads extends as a full one does, but not
	// properties, so its delegates are known only for a file that never says
	// "delegate", which every delegation needs. Both held over 13,636
	// components.
	s.index.IndexParsedFile(fileURI, index.ParsedFile{
		PR:             pr,
		Disk:           true,
		Stamp:          stamp,
		DelegatesKnown: !pr.IsShallow() || parser.IndexFold(pr.Content, "delegate") < 0,
	})
}

// collectCFCFiles walks root and returns all .cfc file paths, by the rule the
// code map and every other scan share.
func (s *Server) collectCFCFiles(root string) []string {
	return cfpath.CollectCFC(s.FS, []string{root})
}

func expandGlob(pattern string) []string {
	return cfpath.ExpandGlob(pattern)
}

func (s *Server) indexRoot(root string) {
	defer indexingGC()()

	s.log.Info("indexing workspace", cflog.String("root", root))

	// The same file set as collectCFCFiles: this walk once had no skip rule, so
	// a folder added mid-session indexed its node_modules and dot-directories
	// that the startup scan would have skipped.
	for _, path := range s.collectCFCFiles(root) {
		fileURI := uri.File(path)
		// Skip files already open in the editor — their buffer
		// content was indexed via didOpen and may be newer than disk.
		if _, open := s.getDocument(fileURI); open {
			continue
		}

		stamp := s.diskStamp(path)

		content, err := vfs.ReadString(s.FS, path)
		if err != nil {
			s.log.Warn("skipping file", cflog.String("path", path), cflog.Err(err))

			continue
		}

		content, isText := cfpath.AsTextString(content)
		if !isText {
			continue
		}

		s.applyIndexResult(fileURI, s.parseContentForIndex(fileURI, content), stamp)
	}
}

// indexingGCPercent is the GOGC an indexing scan runs under. A scan holds a
// file and its parse per worker, and the heap the runtime grows to for that
// is what the process keeps resident afterwards: macOS counts memory handed
// back as resident until the system needs it, so the peak is what a user sees
// for the rest of the session. Collecting at 50% growth rather than 100% took
// acmeweb's peak from ~154MB to ~130MB, for ~6% more indexing time.
const indexingGCPercent = 50

// indexingGCState counts the scans running, so that the GOGC the first one
// replaced is restored when the last one ends: the setting is the process's,
// and a daemon serves several sessions from one process.
var indexingGCState struct {
	sync.Mutex
	running int
	prev    int
}

// indexingGC lowers GOGC for an indexing scan and returns the function that
// restores it. A lower setting, or the collector switched off, is left alone.
func indexingGC() func() {
	indexingGCState.Lock()
	if indexingGCState.running == 0 {
		indexingGCState.prev = debug.SetGCPercent(indexingGCPercent)
		// A lower setting, or -1 for the collector off, is the user's.
		if indexingGCState.prev < indexingGCPercent {
			debug.SetGCPercent(indexingGCState.prev)
		}
	}

	indexingGCState.running++
	indexingGCState.Unlock()

	return func() {
		indexingGCState.Lock()
		indexingGCState.running--

		if indexingGCState.running == 0 {
			debug.SetGCPercent(indexingGCState.prev)
		}

		indexingGCState.Unlock()
	}
}

// applyIndexResultRecovered is applyIndexResult, with a panic recorded and
// the file left out of the index; it reports whether the file was indexed.
// It runs on the goroutine draining the parse results, outside any handler's
// recovery: a panic there ended the language server, and leaving the loop
// would leave the parse workers blocked on a channel nobody reads.
func (s *Server) applyIndexResultRecovered(fileURI uri.URI, file string, pr *parser.ParseResult, stamp index.DiskStamp) (ok bool) {
	defer func() {
		if r := recover(); r != nil {
			cflog.Recovered(s.log, "panic applying an index result", r, cflog.String("file", file))

			ok = false
		}
	}()

	s.applyIndexResult(fileURI, pr, stamp)

	return true
}
