package resolve

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/vfs"
)

func TestReentryMarkBlocksPoisonedCacheWrites(t *testing.T) {
	dir := t.TempDir()
	itemPath := filepath.Join(dir, "Item.cfc")
	factoryPath := filepath.Join(dir, "Factory.cfc")
	callerPath := filepath.Join(dir, "Caller.cfc")
	calleePath := filepath.Join(dir, "Callee.cfc")

	files := map[string]string{
		itemPath:    `component { function ping() {} }`,
		factoryPath: `component { Item function make() { return new Item(); } }`,
		callerPath: `component {
	function run() {
		var f = new Factory();
		var it = f.make();
		var c = new Callee();
		c.use(it);
	}
}`,
		calleePath: `component {
	function use(x) {
		x.ping();
	}
}`,
	}

	paths := make([]string, 0, len(files))
	for p, src := range files {
		if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}

		paths = append(paths, p)
	}

	// Set MaxCallerFiles so parseCallers takes the inline path even without the
	// inHandlerParse guard, isolating argCache poisoning during reentrant
	// plainParse reads.
	r := NewBatchResolver(vfs.OS{}, index.New(), &Settings{
		WorkspaceFolders:      []string{dir},
		InferArgsFiles:        paths,
		CallerInferenceLimits: config.CallerInferenceLimits{MaxCallerFiles: 10},
	})
	r.IndexFiles(paths, nil)

	calleePR := r.ScanParse(calleePath, files[calleePath])

	// Simulate Caller.cfc being mid-parse on this goroutine so argumentFromCallers
	// reenters Caller.cfc and reads its plainParse (where `it = f.make()` has no
	// FuncLookup type). The resulting "" must NOT poison o.argCache.
	frame, reentered := enterHandlerParse(pathKey(callerPath))
	if reentered {
		t.Fatal("unexpected initial reentry")
	}

	tainted := r.argumentFromCallers("x", "use", calleePR, lookupCtx{callers: true})

	leaveHandlerParse(frame)

	if tainted != "" {
		t.Fatalf("expected plainParse reentry to yield empty answer, got %q", tainted)
	}

	// Now outside the reentrant parse, the same lookup must resolve Item.cfc
	// rather than reading a poisoned "" from argCache.
	got := r.argumentFromCallers("x", "use", calleePR, lookupCtx{callers: true})
	if !cfpath.SamePath(got, itemPath) {
		t.Errorf("argumentFromCallers after reentry = %q, want %q", got, itemPath)
	}
}

func TestParseCallersRunsInlineInsideHandlerParse(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "A.cfc")
	b := filepath.Join(dir, "B.cfc")

	for _, p := range []string{a, b} {
		if err := os.WriteFile(p, []byte(`component { function go() {} }`), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	r := NewBatchResolver(vfs.OS{}, index.New(), &Settings{
		WorkspaceFolders: []string{dir},
		InferArgsFiles:   []string{a, b},
	})
	r.IndexFiles([]string{a, b}, nil)

	// Mark A as already being parsed on this goroutine (both flight and stack).
	// If parseCallers spawned a worker goroutine, that worker would block for
	// handlerFlightPatience waiting on this goroutine's flight.
	keyA := pathKey(a)

	flight, mine := r.joinHandlerFlight(keyA)
	if !mine {
		t.Fatal("expected to own flight for A")
	}

	defer flight.land(r, keyA)

	frame, reentered := enterHandlerParse(keyA)
	if reentered {
		t.Fatal("unexpected reentry")
	}

	defer leaveHandlerParse(frame)

	start := time.Now()

	next, stop := r.parseCallers([]string{a, b})
	defer stop()

	seen := 0

	for pf, ok := next(); ok; pf, ok = next() {
		if pf.pr == nil {
			t.Errorf("parseCallers returned nil parse for %s", pf.path)
		}

		seen++
	}

	if seen != 2 {
		t.Errorf("parseCallers yielded %d files, want 2", seen)
	}

	if elapsed := time.Since(start); elapsed >= handlerFlightPatience/2 {
		t.Errorf("parseCallers took %v (hit handlerFlightPatience=%v instead of running inline)", elapsed, handlerFlightPatience)
	}
}

func TestIncluderCacheSeparatesCallersFlag(t *testing.T) {
	dir := t.TempDir()
	itemPath := filepath.Join(dir, "Item.cfc")
	helperPath := filepath.Join(dir, "Helper.cfc")
	callerPath := filepath.Join(dir, "Caller.cfc")
	viewPath := filepath.Join(dir, "view.cfm")

	files := map[string]string{
		itemPath: `component { function ping() {} }`,
		viewPath: `<cfset item.ping() />`,
		helperPath: `<cfcomponent>
	<cffunction name="render">
		<cfargument name="item">
		<cfinclude template="view.cfm">
	</cffunction>
</cfcomponent>`,
		callerPath: `component {
	function go() {
		var h = new Helper();
		h.render(new Item());
	}
}`,
	}

	paths := make([]string, 0, len(files))
	for p, src := range files {
		if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}

		paths = append(paths, p)
	}

	r := NewBatchResolver(vfs.OS{}, index.New(), &Settings{
		WorkspaceFolders: []string{dir},
		InferArgsFiles:   paths,
	})
	r.IndexFiles(paths, nil)

	viewPR := r.ScanParse(viewPath, files[viewPath])

	// First pass (callers=false) cannot infer helper's untyped argument;
	// second pass (callers=true) must not hit pass 1's cached "".
	if got := r.includerHeld("item", viewPR, nil, lookupCtx{callers: false}); got != "" {
		t.Fatalf("includerHeld(callers=false) = %q, want empty", got)
	}

	got := r.includerHeld("item", viewPR, nil, lookupCtx{callers: true})
	if !cfpath.SamePath(got, itemPath) {
		t.Errorf("includerHeld(callers=true) = %q, want %q", got, itemPath)
	}
}

func TestOwnerCachesSeparateCallerViews(t *testing.T) {
	root := t.TempDir()
	appA := filepath.Join(root, "appA")
	appB := filepath.Join(root, "appB")
	libDir := filepath.Join(root, "lib")

	for _, d := range []string{
		filepath.Join(appA, "shared"),
		filepath.Join(appB, "shared"),
		libDir,
	} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}

	write := func(p, s string) {
		t.Helper()

		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write(filepath.Join(appA, "Application.cfc"), `component { this.mappings["/shared"] = getDirectoryFromPath(getCurrentTemplatePath()) & "shared"; }`)
	write(filepath.Join(appB, "Application.cfc"), `component { this.mappings["/shared"] = getDirectoryFromPath(getCurrentTemplatePath()) & "shared"; }`)

	targetA := filepath.Join(appA, "shared", "Target.cfc")
	targetB := filepath.Join(appB, "shared", "Target.cfc")

	write(targetA, `component { function fromA() {} }`)
	write(targetB, `component { function fromB() {} }`)

	lazyPath := filepath.Join(libDir, "Holder.cfc")
	write(lazyPath, `component {
	function getTarget() {
		if (!isObject(variables.target)) {
			variables.target = createObject("component", "shared.Target");
		}
		return variables.target;
	}
}`)

	allFiles := []string{targetA, targetB, lazyPath}
	r := NewBatchResolver(vfs.OS{}, index.New(), &Settings{
		WorkspaceFolders: []string{root},
		InferArgsFiles:   allFiles,
	})
	r.IndexFiles(allFiles, nil)

	fd := r.Index.FunctionInFile(cfpath.ToURI(lazyPath), "getTarget")
	if fd == nil {
		t.Fatal("missing Holder.getTarget in index")
	}

	gotA := r.forCaller(appA).lazyGetterReturn(fd)
	gotB := r.forCaller(appB).lazyGetterReturn(fd)

	if !cfpath.SamePath(gotA, targetA) {
		t.Errorf("appA lazyGetterReturn = %q, want %q", gotA, targetA)
	}

	if !cfpath.SamePath(gotB, targetB) {
		t.Errorf("appB lazyGetterReturn = %q, want %q", gotB, targetB)
	}
}

func TestFewDeclarersAndDistinctiveIgnoreTemplates(t *testing.T) {
	dir := t.TempDir()
	r := &Resolver{FS: vfs.OS{}, Index: index.New(), WorkspaceFolders: []string{dir}}

	widgetPath := filepath.Join(dir, "WidgetService.cfc")
	r.Index.IndexFile(cfpath.ToURI(widgetPath), `component { function uniqueOp() {} function computeWidgetTotal() {} }`)

	for _, name := range []string{"Alpha.cfc", "Beta.cfc", "Gamma.cfc"} {
		r.Index.IndexFile(cfpath.ToURI(filepath.Join(dir, name)), `component { function uniqueOp() {} }`)
	}

	// A lazily-indexed .cfm helper also declares both names; it must not push
	// fewDeclarersNamedLike past maxFewDeclarers (4) or break isDistinctiveMember.
	r.Index.IndexFile(cfpath.ToURI(filepath.Join(dir, "helper.cfm")), `<cffunction name="uniqueOp"></cffunction><cffunction name="computeWidgetTotal"></cffunction>`)

	if got := r.fewDeclarersNamedLike("widget", "uniqueOp"); !cfpath.SamePath(got, widgetPath) {
		t.Errorf("fewDeclarersNamedLike = %q, want %q", got, widgetPath)
	}

	call := &parser.CallSite{Variable: "x", FuncName: "computeWidgetTotal"}
	if !r.isDistinctiveMember(call, "variable 'x' has no component ref") {
		t.Error("isDistinctiveMember returned false when the second declarer was a .cfm template")
	}
}

func TestIncludeGraphAndEffectiveMappingsAreDeterministic(t *testing.T) {
	dir := t.TempDir()
	shared := filepath.Join(dir, "shared.cfm")
	a := filepath.Join(dir, "a.cfm")
	b := filepath.Join(dir, "b.cfm")
	c := filepath.Join(dir, "c.cfm")

	for _, p := range []string{shared, a, b, c} {
		if err := os.WriteFile(p, []byte(""), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	idx := index.New()
	idx.SetIncludes(cfpath.ToURI(c), []string{"shared.cfm"})
	idx.SetIncludes(cfpath.ToURI(a), []string{"shared.cfm"})
	idx.SetIncludes(cfpath.ToURI(b), []string{"shared.cfm"})

	want := []string{a, b, c}
	slices.Sort(want)

	for range 20 {
		r := &Resolver{FS: vfs.OS{}, Index: idx, WorkspaceFolders: []string{dir}}
		got := r.IncludersOf(shared)

		if !slices.Equal(got, want) {
			t.Fatalf("IncludersOf = %v, want %v", got, want)
		}
	}

	// EffectiveMappings must deduplicate slash-variant keys so Application.cfc's
	// "/shared" does not survive alongside r.Mappings' "shared".
	appDir := t.TempDir()
	overrideDir := t.TempDir()
	appTarget := filepath.Join(appDir, "appShared")

	if err := os.MkdirAll(appTarget, 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(appDir, "Application.cfc"), []byte(`component { this.mappings["/shared"] = getDirectoryFromPath(getCurrentTemplatePath()) & "appShared"; }`), 0o600); err != nil {
		t.Fatal(err)
	}

	r := &Resolver{
		FS:               vfs.OS{},
		WorkspaceFolders: []string{appDir},
		Mappings:         map[string]string{"shared": overrideDir},
	}

	got := r.EffectiveMappings(appDir)
	if len(got) != 1 || got["shared"] != overrideDir {
		t.Errorf("EffectiveMappings = %v, want single overridden key shared=%q", got, overrideDir)
	}
}

func TestCallbackSlotIsDeterministicAcrossMultipleArgumentAliases(t *testing.T) {
	pieces := [][]parser.Token{
		producerTokens("argumentCollection = arguments"),
	}
	aliases := callbackAliasSet{
		"arguments.fn": true,
		"arguments.cb": true,
	}

	first, _, ok := callbackSlot(pieces, aliases)
	if !ok || first != "arguments.cb" {
		t.Fatalf("callbackSlot = (%q, %v), want (%q, true)", first, ok, "arguments.cb")
	}

	for range 50 {
		got, _, ok := callbackSlot(pieces, aliases)
		if !ok || got != first {
			t.Fatalf("callbackSlot flapped: got (%q, %v), want (%q, true)", got, ok, first)
		}
	}
}
