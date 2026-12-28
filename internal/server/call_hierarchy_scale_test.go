package server

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	cfpath "github.com/cfmleditor/clif/internal/path"
	"go.lsp.dev/protocol"
)

// A caller file is read, and its lines found, once for the incoming calls to a
// method, not once for each call in it: with 8,000 calls in one file the answer
// took 871 ms, growing with the square of the file.
//
// Four times the calls allocate about four times as much, and sixteen when the
// file is read for each. Memory is measured and not time, which on a busy
// machine went past any limit.
func TestIncomingCallsOfAFileWithManyCallsAreLinear(t *testing.T) {
	const calls = 2000

	few, many := incomingCallsMemory(t, calls), incomingCallsMemory(t, 4*calls)
	if many > 8*few {
		t.Errorf("incoming calls allocated %d bytes for %d calls in one file and %d for %d", few, calls, many, 4*calls)
	}
}

// incomingCallsMemory is how much a new server allocates to list the incoming
// calls of a method that one page calls so many times.
func incomingCallsMemory(t *testing.T, calls int) uint64 {
	t.Helper()

	dir := t.TempDir()
	svcSrc := "component {\n\tpublic void function foo() {}\n}\n"

	if err := os.WriteFile(filepath.Join(dir, "Svc.cfc"), []byte(svcSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	page := "<cfscript>\nsvc = new Svc();\n" + strings.Repeat("svc.foo();\n", calls) + "</cfscript>\n"
	if err := os.WriteFile(filepath.Join(dir, "page.cfm"), []byte(page), 0o600); err != nil {
		t.Fatal(err)
	}

	s := newTestServer()
	s.References = true
	s.WorkspaceFolders = []string{dir}
	s.indexWorkspace()

	svcURI := cfpath.ToURI(filepath.Join(dir, "Svc.cfc"))
	openDoc(t, s, svcURI, svcSrc)

	items := prepareCallHierarchy(t, s, svcURI, protocol.Position{Line: 1, Character: 25})
	if len(items) != 1 {
		t.Fatalf("prepareCallHierarchy = %+v, want one item", items)
	}

	var before, after runtime.MemStats

	runtime.ReadMemStats(&before)

	incoming := incomingCalls(t, s, &items[0])

	runtime.ReadMemStats(&after)

	ranges := 0

	for i := range incoming {
		for _, r := range incoming[i].FromRanges {
			// "svc.foo();" on its own line: foo is at columns 4 to 7.
			if r.Start.Character != 4 || r.End.Character != 7 {
				t.Fatalf("a call's range is %+v, want columns 4-7", r)
			}

			ranges++
		}
	}

	if ranges != calls {
		t.Errorf("got %d call ranges, want %d", ranges, calls)
	}

	return after.TotalAlloc - before.TotalAlloc
}
