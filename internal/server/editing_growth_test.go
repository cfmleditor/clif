package server

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/metrics"
	"slices"
	"strings"
	"testing"
	"time"

	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
)

// Typing and saving must not cost more the longer a session goes on. An editor
// session is repeated round after round, each one typing into two documents,
// saving them and Application.cfc (which rebuilds the resolver), generating a
// lint report and reopening a document, and the last rounds are compared with
// the first. Every round does the same work on the same text, so what grows is
// something the server kept: a parse that lists an entry once more per
// keystroke, a cache that holds each resolver a save replaced, a timer or a
// goroutine that is never stopped.
//
// Allocated bytes stand for the work done, since they barely move with the
// load on the machine. CPU time catches a loop that allocates nothing, and does
// move: it is compared between the quietest round at each end, with a wide
// margin, and not at all under the race detector, where identical rounds on a
// shared CI runner took from 3.6s to 9.2s.
func TestEditingAndSavingDoNotGrow(t *testing.T) {
	const (
		warmUp   = 3
		measured = 12
		compared = 4 // rounds taken at each end of the measured ones

		heapSlack      = 3 << 20
		goroutineSlack = 3
		allocFactor    = 1.3
		cpuFactor      = 2.5
		cpuSlack       = 0.2 // seconds
	)

	s := startEditingSession(t)

	var heap, goroutines, alloc, cpu []float64

	for round := range warmUp + measured {
		before := readUsage()

		s.round(round)
		s.waitUntilQuiet()

		after := readUsage()

		t.Logf("round %2d: heap %.1fMB, %d goroutines, allocated %.1fMB, cpu %.2fs",
			round, float64(after.heap)/(1<<20), after.goroutines,
			float64(after.allocated-before.allocated)/(1<<20), after.cpu-before.cpu)

		if round < warmUp {
			continue
		}

		heap = append(heap, float64(after.heap))
		goroutines = append(goroutines, float64(after.goroutines))
		alloc = append(alloc, float64(after.allocated-before.allocated))
		cpu = append(cpu, after.cpu-before.cpu)
	}

	// quietest is for CPU time, which other work on the machine only adds to.
	quietest := func(values []float64) (first, last float64) {
		return slices.Min(values[:compared]), slices.Min(values[len(values)-compared:])
	}

	ends := func(values []float64) (first, last float64) {
		median := func(v []float64) float64 {
			v = slices.Sorted(slices.Values(v))

			return (v[(len(v)-1)/2] + v[len(v)/2]) / 2
		}

		return median(values[:compared]), median(values[len(values)-compared:])
	}

	if first, last := ends(heap); last-first > heapSlack {
		t.Errorf("memory kept grows as the session goes on: %.1fMB, then %.1fMB %d rounds later",
			first/(1<<20), last/(1<<20), measured-compared)
	}

	if first, last := ends(goroutines); last-first > goroutineSlack {
		t.Errorf("goroutines pile up as the session goes on: %.0f, then %.0f", first, last)
	}

	if first, last := ends(alloc); last > first*allocFactor {
		t.Errorf("the same typing and saving allocates more as the session goes on: %.1fMB a round, then %.1fMB",
			first/(1<<20), last/(1<<20))
	}

	if first, last := quietest(cpu); !raceDetector && last > first*cpuFactor+cpuSlack {
		t.Errorf("the same typing and saving takes more CPU as the session goes on: %.2fs a round, then %.2fs",
			first, last)
	}
}

type usage struct {
	heap       uint64
	allocated  uint64
	goroutines int
	cpu        float64
}

// readUsage collects first, so that heap is what is still held, and because
// the runtime brings its CPU counters up to date at a collection.
func readUsage() usage {
	runtime.GC()
	runtime.GC()

	var m runtime.MemStats

	runtime.ReadMemStats(&m)

	sample := []metrics.Sample{{Name: "/cpu/classes/user:cpu-seconds"}}
	metrics.Read(sample)

	return usage{
		heap:       m.HeapAlloc,
		allocated:  m.TotalAlloc,
		goroutines: runtime.NumGoroutine(),
		cpu:        sample[0].Value.Float64(),
	}
}

type editingSession struct {
	t       *testing.T
	client  *workflowClient
	root    string
	files   map[string]string // the text of each file the session saves
	version int32
}

const (
	editedComponent = "pkg/C0.cfc"
	editedPage      = "page.cfm"
)

// startEditingSession writes a workspace of components that call one another,
// large enough that keeping any of it once per save shows, and opens two of
// its files in a server talking over a pipe, as an editor's does.
func startEditingSession(t *testing.T) *editingSession {
	t.Helper()

	files := map[string]string{
		".clif.json": `{"linting": {"enabled": true}}`,
		"Application.cfc": "component {\n\tthis.name = \"growth\";\n" +
			"\tthis.mappings[\"/pkg\"] = getDirectoryFromPath(getCurrentTemplatePath()) & \"pkg/\";\n}\n",
	}

	const components, functions = 60, 30

	for c := range components {
		var b strings.Builder

		fmt.Fprintf(&b, "component {\n\tvariables.next = createObject(\"component\", \"pkg.C%d\");\n", (c+1)%components)

		for f := range functions {
			fmt.Fprintf(&b, "\n\tpublic any function get%d(required any arg) {\n"+
				"\t\tvar result = variables.next.get%d(arguments.arg);\n"+
				"\t\trequest.seen%d = result;\n\t\treturn result;\n\t}\n", f, (f+1)%functions, f)
		}

		b.WriteString("}\n")
		files[fmt.Sprintf("pkg/C%d.cfc", c)] = b.String()
	}

	var page strings.Builder

	for i := range 100 {
		fmt.Fprintf(&page, "<cfset o%d = createObject(\"component\", \"pkg.C%d\")>\n"+
			"<cfoutput>#o%d.get1(url.id)# <a href=\"page.cfm?id=%d\">next</a></cfoutput>\n", i, i%components, i, i)
	}

	files[editedPage] = page.String()

	// Pages that link and post to one another, which the rules about request
	// values read across the whole workspace.
	const pages = 80

	filler := strings.Repeat("<p>Some text that a page holds and nothing reads.</p>\n", 150)

	for p := range pages {
		next := (p + 1) % pages
		files[fmt.Sprintf("pages/p%d.cfm", p)] = fmt.Sprintf("<cfoutput><a href=\"p%d.cfm?item%d=1\">next</a></cfoutput>\n"+
			"<form action=\"p%d.cfm\"><input name=\"field%d\"></form>\n<cfset seen = url.item%d>\n", next, next, next, next, p) + filler
	}

	s := &editingSession{t: t, root: t.TempDir(), files: files, version: 1}

	for name := range files {
		s.write(name, files[name])
	}

	// As startWorkflow does, and hearing when an export has finished.
	s.client = startWorkflowWithCapabilities(t, s.root, map[string]any{"workspace": map[string]any{
		"didChangeWatchedFiles": map[string]bool{"dynamicRegistration": false},
	}}, protocol.MethodWindowShowMessage)
	s.open(editedComponent)
	s.open(editedPage)
	s.waitUntilQuiet()

	return s
}

func (s *editingSession) path(name string) string {
	return filepath.Join(s.root, filepath.FromSlash(name))
}

func (s *editingSession) document(name string) protocol.TextDocumentIdentifier {
	return protocol.TextDocumentIdentifier{URI: cfpath.ToURI(s.path(name))}
}

func (s *editingSession) write(name, text string) {
	s.t.Helper()

	if err := os.MkdirAll(filepath.Dir(s.path(name)), 0o700); err != nil {
		s.t.Fatal(err)
	}

	if err := os.WriteFile(s.path(name), []byte(text), 0o600); err != nil {
		s.t.Fatal(err)
	}
}

func (s *editingSession) open(name string) {
	s.client.open(s.path(name), s.files[name])
}

func (s *editingSession) change(name string, from, to protocol.Position, text string) {
	s.version++
	s.client.notify(protocol.MethodTextDocumentDidChange, protocol.DidChangeTextDocumentParams{
		TextDocument: protocol.VersionedTextDocumentIdentifier{
			TextDocumentIdentifier: s.document(name), Version: s.version,
		},
		ContentChanges: []protocol.TextDocumentContentChangeEvent{
			&protocol.TextDocumentContentChangePartial{Range: protocol.Range{Start: from, End: to}, Text: text},
		},
	})
}

// typeAndUndo types statement at the start of line a character at a time,
// asking for completion and hover along the way, and then removes it, leaving
// the document as it was.
func (s *editingSession) typeAndUndo(name string, line uint32, statement string) {
	start := protocol.Position{Line: line}

	s.change(name, start, start, "\n")

	col := uint32(0)

	for i, r := range statement {
		at := protocol.Position{Line: line, Character: col}
		s.change(name, at, at, string(r))

		col++

		if i%6 == 5 {
			where := protocol.TextDocumentPositionParams{
				TextDocument: s.document(name), Position: protocol.Position{Line: line, Character: col},
			}

			var ignored any

			s.client.call(protocol.MethodTextDocumentCompletion, protocol.CompletionParams{TextDocumentPositionParams: where}, &ignored)
			s.client.call(protocol.MethodTextDocumentHover, protocol.HoverParams{TextDocumentPositionParams: where}, &ignored)
		}
	}

	s.change(name, start, protocol.Position{Line: line + 1}, "")
}

func (s *editingSession) save(name, text string) {
	s.write(name, text)
	s.client.notify(protocol.MethodTextDocumentDidSave, protocol.DidSaveTextDocumentParams{TextDocument: s.document(name)})
}

func (s *editingSession) round(n int) {
	// Inside a function, and between functions, where an edit is handled
	// differently.
	s.typeAndUndo(editedComponent, 4, "var zz = variables.next.get2(arguments.arg);")
	s.typeAndUndo(editedComponent, 2, "variables.other = variables.next;")
	s.typeAndUndo(editedPage, 2, "<cfset zz = o1.get3(url.id)>")

	// Each save differs from the one before it, and no round's text is longer
	// than another's.
	mark := fmt.Sprintf("// save %d\n", n%10)

	s.save(editedComponent, s.files[editedComponent]+mark)
	s.save("Application.cfc", s.files["Application.cfc"]+mark)
	s.save(editedPage, s.files[editedPage])

	var ignored any

	s.client.call(protocol.MethodWorkspaceExecuteCommand, map[string]any{"command": "clif.exportLint"}, &ignored)
	s.client.waitForEvent(protocol.MethodWindowShowMessage, lintExported)

	s.client.notify(protocol.MethodTextDocumentDidClose, protocol.DidCloseTextDocumentParams{TextDocument: s.document(editedPage)})
	s.open(editedPage)
}

// lintExported reports whether params, a message shown, says a lint export is
// done. Waiting for a quiet server alone is not enough: on a busy machine an
// export can stand still for longer than that, and the next one is refused.
func lintExported(params []byte) bool {
	return bytes.Contains(params, []byte("The lint report: "))
}

// waitUntilQuiet waits for the debounced and background work a round set off.
// A server that never goes quiet is using CPU with nothing asked of it.
func (s *editingSession) waitUntilQuiet() {
	s.t.Helper()

	const (
		// Longer than every debounce delay in the server.
		window = 400 * time.Millisecond
		quiet  = 256 << 10
	)

	var m runtime.MemStats

	deadline := time.Now().Add(30 * time.Second)

	for {
		runtime.ReadMemStats(&m)
		allocated := m.TotalAlloc

		time.Sleep(window)

		runtime.ReadMemStats(&m)

		if m.TotalAlloc-allocated < quiet {
			return
		}

		if time.Now().After(deadline) {
			s.t.Fatalf("the server is still busy 30s after the last message: %dKB allocated in the last %v",
				(m.TotalAlloc-allocated)>>10, window)
		}
	}
}
