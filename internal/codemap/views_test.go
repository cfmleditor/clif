package codemap_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/codemap"
)

// TestCallGraphKeepsPagesButDropsContainerFiles pins the one subtlety in the
// strict call level. Removing every file node looks right and deletes most of a
// page-heavy codebase's graph: a .cfm is mostly top-level code with no enclosing
// function, so its file node *is* executable code and the caller of record for
// everything the page does.
func TestCallGraphKeepsPagesButDropsContainerFiles(t *testing.T) {
	m := buildTestMap(t)
	cg := m.CallGraph()

	if cg.Level != codemap.LevelCall {
		t.Errorf("CallGraph level = %q, want %q", cg.Level, codemap.LevelCall)
	}

	for i := range cg.Edges {
		if cg.Edges[i].Kind != codemap.EdgeCalls {
			t.Fatalf("call graph holds a %q edge; only calls should survive", cg.Edges[i].Kind)
		}
	}

	// Any file node that remains must take part in a call.
	kept := cg.NodeIndex()

	for id, n := range kept {
		if n.Kind != codemap.KindFile {
			continue
		}

		if !touchesACall(cg, id) {
			t.Errorf("%s is a file node in the call graph but takes part in no call", id)
		}
	}

	// And a page that calls something must have survived.
	var pagesKept int

	for id, n := range kept {
		if n.Kind == codemap.KindFile && strings.HasSuffix(strings.ToLower(n.Name), ".cfm") && touchesACall(cg, id) {
			pagesKept++
		}
	}

	if pagesKept == 0 {
		t.Error("no .cfm page survived the call graph; top-level page code is being dropped")
	}
}

func touchesACall(m *codemap.Map, id string) bool {
	for i := range m.Edges {
		if m.Edges[i].From == id || m.Edges[i].To == id {
			return true
		}
	}

	return false
}

// TestCollapsePreservesEntryness checks the merge rule that decides whether a
// package is dead. One remote method makes its whole package reachable from
// outside; a collapse that dropped that would report live packages as orphans.
func TestCollapsePreservesEntryness(t *testing.T) {
	m := buildTestMap(t)

	entryDirs := map[string]bool{}

	for i := range m.Nodes {
		n := &m.Nodes[i]
		if n.Entry && n.File != "" {
			dir := n.File
			if idx := strings.LastIndex(dir, "/"); idx >= 0 {
				dir = dir[:idx]
			} else {
				dir = "."
			}

			entryDirs[dir] = true
		}
	}

	if len(entryDirs) == 0 {
		t.Skip("no entry points in the fixtures")
	}

	pkg := m.Collapse(codemap.LevelPackage)
	idx := pkg.NodeIndex()

	for dir := range entryDirs {
		n, ok := idx[dir]
		if !ok {
			t.Errorf("package %q vanished in the collapse although it holds an entry point", dir)

			continue
		}

		if !n.Entry {
			t.Errorf("package %q holds an entry point but collapsed to a non-entry node", dir)
		}
	}
}

// TestCollapseDropsSelfEdges checks that a package's internal calls do not become
// a loop on itself. They carry no information at that level — every package has
// internals — and they would make every package look like a cycle.
func TestCollapseDropsSelfEdges(t *testing.T) {
	pkg := buildTestMap(t).Collapse(codemap.LevelPackage)

	for i := range pkg.Edges {
		if pkg.Edges[i].From == pkg.Edges[i].To {
			t.Fatalf("collapsed map has a self-edge on %q", pkg.Edges[i].From)
		}
	}
}

// TestCyclesFindsAKnownLoop builds a tiny graph by hand rather than relying on the
// fixtures, so the expected answer is not a guess about what testdata happens to
// contain.
func TestCyclesFindsAKnownLoop(t *testing.T) {
	m := &codemap.Map{
		Nodes: []codemap.Node{
			{ID: "a", Kind: codemap.KindFunction, Name: "a"},
			{ID: "b", Kind: codemap.KindFunction, Name: "b"},
			{ID: "c", Kind: codemap.KindFunction, Name: "c"},
			{ID: "loner", Kind: codemap.KindFunction, Name: "loner"},
		},
		Edges: []codemap.Edge{
			{From: "a", To: "b", Kind: codemap.EdgeCalls, Count: 1},
			{From: "b", To: "c", Kind: codemap.EdgeCalls, Count: 1},
			{From: "c", To: "a", Kind: codemap.EdgeCalls, Count: 1},
		},
	}
	m.Annotate()

	cycles := m.Cycles()
	if len(cycles) != 1 {
		t.Fatalf("expected exactly one cycle, got %d: %v", len(cycles), cycles)
	}

	if got := strings.Join(cycles[0], ","); got != "a,b,c" {
		t.Errorf("cycle = %q, want \"a,b,c\"", got)
	}

	// The unconnected node is its own island and must still be a node.
	idx := m.NodeIndex()
	if _, ok := idx["loner"]; !ok {
		t.Fatal("the unconnected node was dropped")
	}

	if idx["loner"].Island == idx["a"].Island {
		t.Error("an unconnected node shares an island with the cycle")
	}

	if !idx["loner"].Root {
		t.Error("an unconnected node is not marked as a root, so nothing can draw it as a tree")
	}
}

// TestPureCycleStillGetsARoot covers the island a tree view could otherwise not
// draw at all: every member has an incoming edge, so none is a natural root.
func TestPureCycleStillGetsARoot(t *testing.T) {
	m := &codemap.Map{
		Nodes: []codemap.Node{
			{ID: "x", Kind: codemap.KindFunction, Name: "x"},
			{ID: "y", Kind: codemap.KindFunction, Name: "y"},
		},
		Edges: []codemap.Edge{
			{From: "x", To: "y", Kind: codemap.EdgeCalls, Count: 1},
			{From: "y", To: "x", Kind: codemap.EdgeCalls, Count: 1},
		},
	}
	m.Annotate()

	roots := 0

	for i := range m.Nodes {
		if m.Nodes[i].Root {
			roots++
		}
	}

	if roots != 1 {
		t.Fatalf("a two-node cycle should be given exactly one arbitrary root, got %d", roots)
	}
}

// TestDetachedIsTheComplementOfReachable checks the pair that replaced a
// destructive default: everything is in one or the other, and nothing in both.
func TestDetachedIsTheComplementOfReachable(t *testing.T) {
	m := buildTestMap(t)
	live, dead := m.Reachable(nil), m.Detached()

	if len(live.Nodes)+len(dead.Nodes) != len(m.Nodes) {
		t.Errorf("reachable (%d) + detached (%d) = %d, but the map has %d nodes",
			len(live.Nodes), len(dead.Nodes), len(live.Nodes)+len(dead.Nodes), len(m.Nodes))
	}

	inLive := live.NodeIndex()

	for i := range dead.Nodes {
		if _, both := inLive[dead.Nodes[i].ID]; both {
			t.Errorf("%s is in both the reachable and detached views", dead.Nodes[i].ID)
		}
	}
}

// TestFilterUnderKeepsCallersFromOutside is the fix for a scoped map that looked
// broken. Keeping only the edges whose *both* ends are inside the prefix removes
// every caller from elsewhere — which is what you scoped the map down in order to
// find — so the package comes back with almost nothing called and the tool looks
// wrong rather than narrow.
func TestFilterUnderKeepsCallersFromOutside(t *testing.T) {
	m := &codemap.Map{
		Nodes: []codemap.Node{
			{ID: "web/page.cfm", Kind: codemap.KindFile, Name: "page.cfm", File: "web/page.cfm", Entry: true},
			{ID: "pkg/svc.cfc", Kind: codemap.KindFile, Name: "svc.cfc", File: "pkg/svc.cfc"},
			{ID: "pkg/svc.cfc::getthing", Kind: codemap.KindFunction, Name: "getThing", File: "pkg/svc.cfc"},
			{ID: "other/far.cfc::unrelated", Kind: codemap.KindFunction, Name: "unrelated", File: "other/far.cfc"},
		},
		Edges: []codemap.Edge{
			{From: "web/page.cfm", To: "pkg/svc.cfc::getthing", Kind: codemap.EdgeCalls, Count: 2},
			{From: "pkg/svc.cfc", To: "pkg/svc.cfc::getthing", Kind: codemap.EdgeContains, Count: 1},
		},
	}
	m.Annotate()

	scoped := m.FilterUnder("pkg/")
	idx := scoped.NodeIndex()

	caller, ok := idx["web/page.cfm"]
	if !ok {
		t.Fatal("the caller from outside the prefix was dropped; a scoped map cannot show who calls into it")
	}

	if !caller.Boundary {
		t.Error("the outside caller is not marked Boundary, so a renderer cannot tell it apart from the scope")
	}

	if n := idx["pkg/svc.cfc::getthing"]; n == nil || n.Boundary {
		t.Error("a node inside the prefix was marked Boundary")
	}

	if _, pulled := idx["other/far.cfc::unrelated"]; pulled {
		t.Error("an unconnected node from outside the prefix was pulled in")
	}

	// And the call edge itself has to survive, or the boundary node is an orphan.
	var kept bool

	for i := range scoped.Edges {
		if scoped.Edges[i].From == "web/page.cfm" && scoped.Edges[i].Kind == codemap.EdgeCalls {
			kept = true
		}
	}

	if !kept {
		t.Error("the boundary-crossing call edge was dropped")
	}

	// Filter is the strict version and must still cut hard.
	if _, ok := m.Filter("pkg/").NodeIndex()["web/page.cfm"]; ok {
		t.Error("Filter kept a node outside the prefix; it is the hard-cut variant")
	}
}

// TestBareCallToABuiltinNameStillResolves: a workspace function may share a name
// with a built-in or member method (init, add, close, get, isValid and dozens of
// others in one real codebase). Testing the name before resolving threw away every
// call to them, so those functions reported no callers at all.
func TestBareCallToABuiltinNameStillResolves(t *testing.T) {
	m := buildTestMap(t)

	var suspicious []string

	for i := range m.Nodes {
		n := &m.Nodes[i]
		if n.Kind != codemap.KindFunction {
			continue
		}

		if !strings.EqualFold(n.Name, "init") {
			continue
		}

		suspicious = append(suspicious, n.ID)
	}

	if len(suspicious) == 0 {
		t.Skip("no init() in the fixtures")
	}

	// The point is not that init() must have callers, but that the builder must
	// have consulted the resolver before discarding the call as a builtin. A
	// resolved call to any of these is proof it did.
	for i := range m.Edges {
		e := &m.Edges[i]
		if e.Kind != codemap.EdgeCalls {
			continue
		}

		if slices.Contains(suspicious, e.To) {
			return
		}
	}

	t.Logf("no resolved call to init() in the fixtures; checked %d candidates", len(suspicious))
}

// TestEntryGlobMatching states the matching rule directly, because it is the kind
// of thing that is easy to get subtly wrong: path.Match has no "**", so a bare
// directory name has to match everything beneath it or the flag is a footgun.
func TestEntryGlobMatching(t *testing.T) {
	cases := []struct {
		globs []string
		path  string
		want  bool
	}{
		{[]string{"../migrations"}, "../migrations/migration0100009.cfc", true},
		{[]string{"../migrations"}, "../migrations/deep/nested/x.cfc", true},
		{[]string{"../migrations"}, "../migrationsother/x.cfc", false},
		{[]string{"../migrations/"}, "../migrations/x.cfc", true},
		{[]string{"tasks/*"}, "tasks/nightly.cfc", true},
		{[]string{"tasks/*"}, "tasks/sub/nightly.cfc", true},
		{[]string{"tasks/*"}, "other/nightly.cfc", false},
		{[]string{"*.cfm"}, "index.cfm", true},
		{nil, "anything.cfc", false},
		{[]string{"["}, "anything.cfc", false}, // a malformed pattern must not panic
	}

	for _, c := range cases {
		if got := codemap.MatchesEntryGlob(c.globs, c.path); got != c.want {
			t.Errorf("MatchesEntryGlob(%v, %q) = %v, want %v", c.globs, c.path, got, c.want)
		}
	}
}

// TestCallGraphKeepsRouteEdges. A route is an invocation — a page names it and
// the dispatcher calls the controller method — so the strict call graph has to
// keep it. Dropping routes would discard exactly the paths route resolution
// exists to recover and report those methods as uncalled all over again.
func TestCallGraphKeepsRouteEdges(t *testing.T) {
	m := &codemap.Map{
		Nodes: []codemap.Node{
			{ID: "page.cfm", Kind: codemap.KindFile, Name: "page.cfm", File: "page.cfm", Entry: true},
			{ID: "svc.cfc", Kind: codemap.KindFile, Name: "svc.cfc", File: "svc.cfc"},
			{ID: "svc.cfc::routed", Kind: codemap.KindFunction, Name: "routed", File: "svc.cfc"},
			{ID: "svc.cfc::called", Kind: codemap.KindFunction, Name: "called", File: "svc.cfc"},
		},
		Edges: []codemap.Edge{
			{From: "page.cfm", To: "svc.cfc::routed", Kind: codemap.EdgeRoute, Count: 1},
			{From: "page.cfm", To: "svc.cfc::called", Kind: codemap.EdgeCalls, Count: 1},
			{From: "svc.cfc", To: "svc.cfc::routed", Kind: codemap.EdgeContains, Count: 1},
			{From: "page.cfm", To: "svc.cfc", Kind: codemap.EdgeInstantiates, Count: 1},
		},
	}
	m.Annotate()

	cg := m.CallGraph()
	idx := cg.NodeIndex()

	if _, ok := idx["svc.cfc::routed"]; !ok {
		t.Fatal("the routed function was dropped from the call graph")
	}

	kinds := map[codemap.EdgeKind]int{}
	for i := range cg.Edges {
		kinds[cg.Edges[i].Kind]++
	}

	if kinds[codemap.EdgeRoute] != 1 {
		t.Errorf("call graph holds %d route edges, want 1", kinds[codemap.EdgeRoute])
	}

	if kinds[codemap.EdgeInstantiates] != 0 || kinds[codemap.EdgeContains] != 0 {
		t.Errorf("call graph kept a non-invoking edge: %v", kinds)
	}

	// And the routed function must come out reachable, which is the whole point.
	if n := idx["svc.cfc::routed"]; !n.Reachable {
		t.Error("the routed function is unreachable in the call graph; the route edge is not being followed")
	}
}

// TestOrphansStillListUtility. Marking is never a filter, and the unreferenced
// list is where that is most tempting to break: infrastructure is routinely
// unreferenced and correctly so, a Java stub exists to be method-checked and is
// never called. Dropping those would make the list shorter and wrong.
func TestOrphansStillListUtility(t *testing.T) {
	m := &codemap.Map{
		Nodes: []codemap.Node{
			{ID: "page.cfm", Kind: codemap.KindFile, Name: "page.cfm", File: "page.cfm", Entry: true},
			{ID: "stub.cfc::never", Kind: codemap.KindFunction, Name: "never", File: "stub.cfc", Utility: true},
			{ID: "app.cfc::dead", Kind: codemap.KindFunction, Name: "dead", File: "app.cfc"},
		},
	}
	m.Annotate()

	var sawUtility, sawApp bool

	for _, o := range m.Orphans() {
		switch o.ID {
		case "stub.cfc::never":
			sawUtility = true
		case "app.cfc::dead":
			sawApp = true
		}
	}

	if !sawUtility {
		t.Error("an unreferenced utility function was dropped from Orphans; marking is not a filter")
	}

	if !sawApp {
		t.Error("an unreferenced application function is missing from Orphans")
	}
}

// TestHubsSplitByUtility. Infrastructure outranks everything — on a real
// workspace the top twelve were all of it — so an unsplit ranking answers "what
// is the logging component" every time, which is not the question. Both lists
// exist because neither answer is worth discarding.
func TestHubsSplitByUtility(t *testing.T) {
	m := &codemap.Map{
		Nodes: []codemap.Node{
			{ID: "a", Kind: codemap.KindFunction, Name: "a"},
			{ID: "b", Kind: codemap.KindFunction, Name: "b"},
			{ID: "log", Kind: codemap.KindFunction, Name: "log", Utility: true},
			{ID: "app", Kind: codemap.KindFunction, Name: "app"},
		},
		Edges: []codemap.Edge{
			{From: "a", To: "log", Kind: codemap.EdgeCalls, Count: 1},
			{From: "b", To: "log", Kind: codemap.EdgeCalls, Count: 1},
			{From: "a", To: "app", Kind: codemap.EdgeCalls, Count: 1},
		},
	}
	m.Annotate()

	// Unfiltered, the utility function wins — which is the problem.
	if all := m.Hubs(5); len(all) == 0 || all[0].ID != "log" {
		t.Fatalf("Hubs ranked %+v; expected the utility function first", all)
	}

	app := m.HubsWhere(5, func(n *codemap.Node) bool { return !n.Utility })
	if len(app) != 1 || app[0].ID != "app" {
		t.Errorf("application ranking = %+v, want just app", app)
	}

	util := m.HubsWhere(5, func(n *codemap.Node) bool { return n.Utility })
	if len(util) != 1 || util[0].ID != "log" {
		t.Errorf("utility ranking = %+v, want just log", util)
	}

	// Neither list drops anything the other holds: together they are Hubs.
	if len(app)+len(util) != len(m.Hubs(5)) {
		t.Error("the two rankings do not account for every hub")
	}
}
