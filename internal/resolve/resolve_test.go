package resolve_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/testutil"
	"github.com/cfmleditor/clif/internal/vfs"
	"go.lsp.dev/uri"
)

// TestCanResolveCall_ResolverFallbackWhenRefDerivesWrongComponent covers the case where
// a variable (objFile) receives a component ref via a broad resolver matching its RHS
// expression (e.g. the "_parent.$1" resolver matches "_parent.getFile()"), but that
// component does not have the called method. The variable-name resolver ("objFile" →
// FileObject) should be tried as a fallback and resolve the call correctly.
func TestCanResolveCall_ResolverFallbackWhenRefDerivesWrongComponent(t *testing.T) {
	dir := testutil.Testdata()

	resolvers := []parser.Resolver{
		// Broad resolver: any call on "_parent" → models.Base. It matches the
		// whole "var objFile = _parent.getFile()" RHS, giving objFile a
		// component ref of models.Base even though that is the wrong type. (A
		// rule matching "_parent" alone types the receiver, and objFile then
		// holds what getFile returns.)
		{Match: `_parent.$1`, Resolve: "models.Base", Prefix: "_parent"},
		// Specific variable-name resolver: objFile → models.FileObject.
		{Match: `objFile`, Resolve: "models.FileObject", Prefix: "objFile"},
	}

	// Tag-based CFC: var objFile = _parent.getFile() followed by objFile.open().
	content := `<cfcomponent>
<cffunction name="testMethod">
	<cfset var objFile = _parent.getFile()>
	<cfset objFile.open()>
</cffunction>
</cfcomponent>`

	fileURI := uri.URI("file://" + filepath.Join(dir, "test_resolve_fallback.cfc"))
	pr := parser.ParseWithOptions(fileURI, content, &parser.ParseOptions{
		Resolvers:    resolvers,
		ExtractCalls: true,
	})

	// Confirm the parser assigned the wrong component to objFile via the _parent resolver.
	var objFileComp string

	for _, ref := range pr.ComponentRefs {
		if ref.Variable == "objFile" {
			objFileComp = ref.Component

			break
		}
	}

	if objFileComp == "" {
		// Also check function-scoped refs.
		for _, scope := range pr.Scopes {
			for _, ref := range pr.FuncComponentRefs(scope.Start, scope.End) {
				if ref.Variable == "objFile" {
					objFileComp = ref.Component

					break
				}
			}
		}
	}

	if objFileComp != "models.Base" {
		t.Fatalf("expected objFile to have ref models.Base (from broad _parent resolver), got %q", objFileComp)
	}

	// Set up a Resolver with the real testdata files indexed.
	idx := index.New()
	fsys := vfs.OS{}

	for _, rel := range []string{"models/Base.cfc", "models/FileObject.cfc"} {
		abs := filepath.Join(dir, rel)

		data, err := fsys.ReadFile(abs)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}

		idx.IndexFile(uri.URI("file://"+abs), string(data))
	}

	r := &resolve.Resolver{
		FS:               fsys,
		Index:            idx,
		Resolvers:        resolvers,
		WorkspaceFolders: []string{dir},
	}

	baseDir := dir

	// Find the objFile.open() call site.
	calls := pr.AllCalls()

	var openCall *parser.CallSite

	for i := range calls {
		if calls[i].FuncName == "open" && calls[i].Variable == "objFile" {
			openCall = &calls[i]

			break
		}
	}

	if openCall == nil {
		t.Fatal("expected to find objFile.open() call site")
	}

	// models.Base does NOT have open(); the fallback to the objFile resolver
	// (→ models.FileObject) should make this resolvable.
	if reason := r.CanResolveCall(new(*openCall), pr, baseDir); reason != "" {
		t.Errorf("expected objFile.open() to resolve, got: %s", reason)
	}
}

// TestCanResolveCall_DeepChainWalksEachHopsReturnType covers a 4-level call chain
// ("kpg.generateKeyPair().getPublic().getParams()" in real usage, here
// gen.generatePair().getPart().getParams()) assigned to an indexed lvalue, so
// the receiver never gets its own ComponentRef. CanResolveCall must walk
// call.Chain — resolving generatePair's return type, then getPart's — before
// checking getParams against the final component (chain.Part).
func TestCanResolveCall_DeepChainWalksEachHopsReturnType(t *testing.T) {
	dir := testutil.Testdata()

	resolvers := []parser.Resolver{
		{Match: `createObject\s*\(\s*['"]java['"]\s*,\s*['"](.+?)['"]\s*\)`, Resolve: "chain.$1", Prefix: "createObject"},
	}

	content := `component {
	function work() {
		var gen = createObject('java', 'Generator');
		variables.cache[1] = gen
			.generatePair()
			.getPart()
			.getParams();
	}
}`

	fileURI := uri.URI("file://" + filepath.Join(dir, "chain", "test_chain.cfc"))
	pr := parser.ParseWithOptions(fileURI, content, &parser.ParseOptions{
		Resolvers:    resolvers,
		ExtractCalls: true,
	})

	idx := index.New()
	fsys := vfs.OS{}

	for _, rel := range []string{"chain/Generator.cfc", "chain/Pair.cfc", "chain/Part.cfc"} {
		abs := filepath.Join(dir, rel)

		data, err := fsys.ReadFile(abs)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}

		idx.IndexFile(uri.URI("file://"+abs), string(data))
	}

	r := &resolve.Resolver{
		FS:               fsys,
		Index:            idx,
		Resolvers:        resolvers,
		WorkspaceFolders: []string{dir},
	}

	baseDir := filepath.Join(dir, "chain")

	calls := pr.AllCalls()

	var getParamsCall *parser.CallSite

	for i := range calls {
		if calls[i].FuncName == "getParams" {
			getParamsCall = &calls[i]

			break
		}
	}

	if getParamsCall == nil {
		t.Fatal("expected to find getParams() call site")
	}

	if reason := r.CanResolveCall(new(*getParamsCall), pr, baseDir); reason != "" {
		t.Errorf("expected getParams() to resolve via chain walk, got: %s", reason)
	}
}

// TestCanResolveCall_ExtendsChainRefLookupWithoutPreIndex covers the case where a parent
// component (in the extends chain) assigns a component ref (e.g. variables.$assert = new Assertion())
// but the parent file was NOT pre-indexed.  The lookup must trigger on-demand indexing of the
// parent so that the ref is visible to CanResolveCall.
func TestCanResolveCall_ExtendsChainRefLookupWithoutPreIndex(t *testing.T) {
	dir := testutil.Testdata()

	// Deliberately do NOT index the parent (models/Base.cfc) before the test.
	idx := index.New()
	fsys := vfs.OS{}

	// Only index FileObject.cfc so methods on it are known.
	objPath := filepath.Join(dir, "models", "FileObject.cfc")

	data, err := fsys.ReadFile(objPath)
	if err != nil {
		t.Fatalf("read FileObject.cfc: %v", err)
	}

	idx.IndexFile(uri.URI("file://"+objPath), string(data))

	r := &resolve.Resolver{
		FS:               fsys,
		Index:            idx,
		WorkspaceFolders: []string{dir},
	}

	// A child component that extends a parent whose CFC lives in the testdata directory.
	// The parent assigns `variables.objFile = new models.FileObject()` (component ref).
	// The child calls `objFile.open()`.
	//
	// We use models/Base.cfc as the "parent" stand-in but write a new in-memory parent
	// that sets the ref. We use testdata/models/FileObject.cfc as the component type.
	parentContent := `component {
	function beforeEach() {
		variables.objFile = new models.FileObject();
	}
}`
	parentPath := filepath.Join(dir, "FakeParent.cfc")
	parentURI := uri.URI("file://" + parentPath)

	// Write temp parent file
	if err := os.WriteFile(parentPath, []byte(parentContent), 0o644); err != nil {
		t.Fatalf("write parent: %v", err)
	}

	defer func() { _ = os.Remove(parentPath) }()

	// Child file: extends FakeParent, calls objFile.open() — ref must come from parent.
	childContent := `component extends="FakeParent" {
	function doWork() {
		objFile.open();
	}
}`
	childURI := uri.URI("file://" + filepath.Join(dir, "FakeChild.cfc"))
	pr := parser.ParseWithOptions(childURI, childContent, &parser.ParseOptions{ExtractCalls: true})

	// Confirm objFile has no ref in the child itself.
	if len(pr.ComponentRefs) != 0 {
		t.Logf("ComponentRefs: %+v", pr.ComponentRefs)
	}

	_ = parentURI

	baseDir := dir

	calls := pr.AllCalls()

	var openCall *parser.CallSite

	for i := range calls {
		if calls[i].FuncName == "open" && calls[i].Variable == "objFile" {
			openCall = &calls[i]

			break
		}
	}

	if openCall == nil {
		t.Fatal("expected objFile.open() call site")
	}

	// CanResolveCall must trigger on-demand indexing of FakeParent.cfc and find the ref.
	if reason := r.CanResolveCall(new(*openCall), pr, baseDir); reason != "" {
		t.Errorf("expected objFile.open() to resolve via parent ref, got: %s", reason)
	}
}

// TestCanResolveCall_ExtendsChainTwoLevels_ThisVarRef covers the case where a component
// ref is assigned two extends-levels up using the chained syntax:
//
//	variables.$assert = this.$assert = new models.FileObject()
//
// The grandparent (level 2) holds the ref; the parent (level 1) just passes extends
// through; the child calls $assert.open().  Neither parent nor grandparent is pre-indexed.
func TestCanResolveCall_ExtendsChainTwoLevels_ThisVarRef(t *testing.T) {
	dir := testutil.Testdata()

	// Grandparent: holds the component ref via chained this./variables. assignment.
	grandParentContent := `component {
	function beforeEach() {
		variables.$assert = this.$assert = new models.FileObject();
	}
}`

	// Middle parent: simply extends grandparent, no refs of its own.
	middleParentContent := `component extends="GrandParentSpec" {}`

	grandParentPath := filepath.Join(dir, "GrandParentSpec.cfc")
	middleParentPath := filepath.Join(dir, "MiddleParentSpec.cfc")

	for path, content := range map[string]string{
		grandParentPath:  grandParentContent,
		middleParentPath: middleParentContent,
	} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}

		t.Cleanup(func() { _ = os.Remove(path) })
	}

	// Only pre-index FileObject so its methods are known; parents are intentionally absent.
	idx := index.New()
	fsys := vfs.OS{}

	objPath := filepath.Join(dir, "models", "FileObject.cfc")

	data, err := fsys.ReadFile(objPath)
	if err != nil {
		t.Fatalf("read FileObject.cfc: %v", err)
	}

	idx.IndexFile(uri.URI("file://"+objPath), string(data))

	r := &resolve.Resolver{
		FS:               fsys,
		Index:            idx,
		WorkspaceFolders: []string{dir},
	}

	// Child: extends MiddleParentSpec, calls $assert.open() with no local ref.
	childContent := `component extends="MiddleParentSpec" {
	function doWork() {
		$assert.open();
	}
}`
	childURI := uri.URI("file://" + filepath.Join(dir, "ChildSpec.cfc"))
	pr := parser.ParseWithOptions(childURI, childContent, &parser.ParseOptions{ExtractCalls: true})

	calls := pr.AllCalls()

	var assertCall *parser.CallSite

	for i := range calls {
		if calls[i].FuncName == "open" && calls[i].Variable == "$assert" {
			assertCall = &calls[i]

			break
		}
	}

	if assertCall == nil {
		t.Fatal("expected $assert.open() call site in child")
	}

	// Resolution must walk up two extends levels to find $assert in GrandParentSpec.
	if reason := r.CanResolveCall(new(*assertCall), pr, dir); reason != "" {
		t.Errorf("expected $assert.open() to resolve via two-level extends chain, got: %s", reason)
	}
}

// TestComponentPath_BareNameIndexFallback covers the case where a component is referenced
// by a bare name (no dots, e.g. extends="BaseAssertionsTest") and the file is not in the
// same directory or workspace root, but IS indexed in the workspace.
func TestComponentPath_BareNameIndexFallback(t *testing.T) {
	dir := testutil.Testdata()

	idx := index.New()
	fsys := vfs.OS{}

	// Index FileObject which lives under testdata/models/
	cfcPath := filepath.Join(dir, "models", "FileObject.cfc")

	data, err := fsys.ReadFile(cfcPath)
	if err != nil {
		t.Fatalf("read FileObject.cfc: %v", err)
	}

	idx.IndexFile(uri.URI("file://"+cfcPath), string(data))

	r := &resolve.Resolver{
		FS:               fsys,
		Index:            idx,
		WorkspaceFolders: []string{dir},
	}

	// Resolve from a directory that is NOT models/ — normal lookup will fail,
	// but the index fallback should find the file.
	got := r.ComponentPath("FileObject", dir)
	if got != cfcPath {
		t.Errorf("ComponentPath(\"FileObject\", dir) = %q, want %q", got, cfcPath)
	}
}

// TestCanResolveCall_ArgumentsTypedDirectLookup covers the case where a call is made
// on a typed argument via ARGUMENTS.x.method() — the resolver should find the component
// type directly from the function definition's argument list without requiring a ComponentRef.
func TestCanResolveCall_ArgumentsTypedDirectLookup(t *testing.T) {
	dir := testutil.Testdata()

	content := `component {
	function work(required models.FileObject doc) {
		ARGUMENTS.doc.open();
	}
}`
	fileURI := uri.URI("file://" + filepath.Join(dir, "test_arg_lookup.cfc"))
	pr := parser.ParseWithOptions(fileURI, content, &parser.ParseOptions{
		ExtractCalls:  true,
		ScanAllScopes: true,
	})

	idx := index.New()
	fsys := vfs.OS{}

	cfcPath := filepath.Join(dir, "models", "FileObject.cfc")

	data, err := fsys.ReadFile(cfcPath)
	if err != nil {
		t.Fatalf("read FileObject.cfc: %v", err)
	}

	idx.IndexFile(uri.URI("file://"+cfcPath), string(data))

	r := &resolve.Resolver{
		FS:               fsys,
		Index:            idx,
		WorkspaceFolders: []string{dir},
	}

	calls := pr.AllCalls()

	var openCall *parser.CallSite

	for i := range calls {
		if calls[i].FuncName == "open" && calls[i].Variable == "ARGUMENTS.doc" {
			openCall = &calls[i]

			break
		}
	}

	if openCall == nil {
		t.Fatal("expected to find ARGUMENTS.doc.open() call site")
	}

	if reason := r.CanResolveCall(new(*openCall), pr, dir); reason != "" {
		t.Errorf("expected ARGUMENTS.doc.open() to resolve via argument type, got: %s", reason)
	}
}

// TestCanResolveCall_ArgumentsPrimitiveTypeMemberMethod covers a primitive-typed
// argument (e.g. type="string") calling a known member/Java-interop method, such
// as ARGUMENTS.password.toCharArray(). Since "string" has no dot, the typed
// direct-lookup path above never fires; CanResolveCall must instead recognize
// the method as a known member method and accept the call without a component.
func TestCanResolveCall_ArgumentsPrimitiveTypeMemberMethod(t *testing.T) {
	dir := testutil.Testdata()

	content := `component {
	function work(required string password) {
		var chars = ARGUMENTS.password.toCharArray();
	}
}`
	fileURI := uri.URI("file://" + filepath.Join(dir, "test_arg_primitive.cfc"))
	pr := parser.ParseWithOptions(fileURI, content, &parser.ParseOptions{
		ExtractCalls:  true,
		ScanAllScopes: true,
	})

	r := &resolve.Resolver{
		FS:               vfs.OS{},
		Index:            index.New(),
		WorkspaceFolders: []string{dir},
	}

	calls := pr.AllCalls()

	var call *parser.CallSite

	for i := range calls {
		if calls[i].FuncName == "toCharArray" {
			call = &calls[i]

			break
		}
	}

	if call == nil {
		t.Fatal("expected to find ARGUMENTS.password.toCharArray() call site")
	}

	if reason := r.CanResolveCall(new(*call), pr, dir); reason != "" {
		t.Errorf("expected ARGUMENTS.password.toCharArray() to resolve as a member method, got: %s", reason)
	}
}

// TestCanResolveCall_OnMissingMethodSkipsVerification verifies that when a
// component defines onMissingMethod, any method call on it is accepted without
// reporting "method not found".
func TestCanResolveCall_OnMissingMethodSkipsVerification(t *testing.T) {
	dir := testutil.Testdata()

	// CFC that calls pageEvent.setDocument() where pageEvent resolves to JavaProxy.
	content := `<cfcomponent>
<cffunction name="generate">
	<cfset var pageEvent = createObject("component", "models.JavaProxy").init()>
	<cfset pageEvent.setDocument(doc)>
</cffunction>
</cfcomponent>`

	fileURI := uri.URI("file://" + filepath.Join(dir, "test_onmissingmethod.cfc"))
	pr := parser.ParseWithOptions(fileURI, content, &parser.ParseOptions{
		ExtractCalls: true,
	})

	idx := index.New()
	fsys := vfs.OS{}

	proxyPath := filepath.Join(dir, "models", "JavaProxy.cfc")

	data, err := fsys.ReadFile(proxyPath)
	if err != nil {
		t.Fatalf("read JavaProxy.cfc: %v", err)
	}

	idx.IndexFile(uri.URI("file://"+proxyPath), string(data))

	r := &resolve.Resolver{
		FS:               fsys,
		Index:            idx,
		WorkspaceFolders: []string{dir},
	}

	calls := pr.AllCalls()

	var setDocCall *parser.CallSite

	for i := range calls {
		if calls[i].FuncName == "setDocument" {
			setDocCall = &calls[i]

			break
		}
	}

	if setDocCall == nil {
		t.Fatal("expected to find pageEvent.setDocument() call site")
	}

	if reason := r.CanResolveCall(new(*setDocCall), pr, dir); reason != "" {
		t.Errorf("expected pageEvent.setDocument() to resolve (onMissingMethod), got: %s", reason)
	}
}

// TestCanResolveCall_NoFollowSkipsMethodVerification verifies the `noFollow` resolver flag:
// when set, CanResolveCall must accept a call as soon as the resolver matches, without
// checking whether the resolved component actually defines the called method. This exercises
// the primary variable-resolver checkpoint (the first of three noFollow checks in
// CanResolveCall). The test proves causation, not just "it passes": the same setup without
// noFollow is shown to fail first, so the pass with noFollow can only be due to the flag.
func TestCanResolveCall_NoFollowSkipsMethodVerification(t *testing.T) {
	dir := testutil.Testdata()

	// phantomVar has no established component ref anywhere in the file, so CanResolveCall
	// falls through to the variable-name resolver. models.Base (see testdata/models/Base.cfc)
	// defines init() and getClassName(), but not doesNotExist().
	content := `<cfcomponent>
<cffunction name="testMethod">
	<cfset phantomVar.doesNotExist()>
</cffunction>
</cfcomponent>`

	fileURI := uri.URI("file://" + filepath.Join(dir, "test_nofollow.cfc"))
	pr := parser.ParseWithOptions(fileURI, content, &parser.ParseOptions{
		ExtractCalls: true,
	})

	calls := pr.AllCalls()

	var call *parser.CallSite

	for i := range calls {
		if calls[i].FuncName == "doesNotExist" {
			call = &calls[i]

			break
		}
	}

	if call == nil {
		t.Fatal("expected to find phantomVar.doesNotExist() call site")
	}

	fsys := vfs.OS{}

	newResolver := func(noFollow bool) *resolve.Resolver {
		return &resolve.Resolver{
			FS:               fsys,
			Index:            index.New(),
			WorkspaceFolders: []string{dir},
			Resolvers: []parser.Resolver{
				{Match: "phantomVar", Resolve: "models.Base", Prefix: "phantomVar", NoFollow: noFollow},
			},
		}
	}

	// Without noFollow, models.Base's lack of doesNotExist() must be reported.
	strict := newResolver(false)
	if reason := strict.CanResolveCall(new(*call), pr, dir); reason == "" {
		t.Fatal("expected phantomVar.doesNotExist() to fail without noFollow (models.Base has no such method)")
	}

	// With noFollow, the same call must be accepted purely because the resolver matched.
	lenient := newResolver(true)
	if reason := lenient.CanResolveCall(new(*call), pr, dir); reason != "" {
		t.Errorf("expected phantomVar.doesNotExist() to resolve with noFollow set, got: %s", reason)
	}
}
