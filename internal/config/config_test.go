package config

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestBoolDefault(t *testing.T) {
	trueVal := true
	falseVal := false

	if !BoolDefault(nil, true) {
		t.Error("expected default true when pointer is nil")
	}

	if BoolDefault(nil, false) {
		t.Error("expected default false when pointer is nil")
	}

	if !BoolDefault(&trueVal, false) {
		t.Error("expected pointer value true to override default false")
	}

	if BoolDefault(&falseVal, true) {
		t.Error("expected pointer value false to override default true")
	}
}

func TestIntDefault(t *testing.T) {
	val := 42

	if got := IntDefault(nil, 100); got != 100 {
		t.Errorf("expected default 100 when pointer is nil, got %d", got)
	}

	if got := IntDefault(&val, 100); got != 42 {
		t.Errorf("expected pointer value 42 to override default, got %d", got)
	}
}

func TestResolvePaths(t *testing.T) {
	if got := ResolvePaths(nil, "/base"); got != nil {
		t.Errorf("expected nil for empty input map, got %v", got)
	}

	if got := ResolvePaths(map[string]string{}, "/base"); got != nil {
		t.Errorf("expected nil for empty (non-nil) input map, got %v", got)
	}

	out := ResolvePaths(map[string]string{
		"rel": "./models",
		"abs": "/already/absolute",
	}, "/base/dir")

	if filepath.ToSlash(out["rel"]) != "/base/dir/models" {
		t.Errorf("expected relative path joined with baseDir, got %q", out["rel"])
	}

	if filepath.ToSlash(out["abs"]) != "/already/absolute" {
		t.Errorf("expected absolute path left untouched, got %q", out["abs"])
	}
}

func TestResolve_MappingsAndBeanPaths(t *testing.T) {
	cfg := &JSON{
		Mappings:  map[string]string{"models": "./src/models"},
		BeanPaths: map[string]string{"UserService": "./services/User.cfc"},
	}

	r := Resolve(cfg, "/proj")

	if filepath.ToSlash(r.Mappings["models"]) != "/proj/src/models" {
		t.Errorf("expected resolved mapping, got %q", r.Mappings["models"])
	}

	if filepath.ToSlash(r.BeanPaths["UserService"]) != "/proj/services/User.cfc" {
		t.Errorf("expected resolved bean path, got %q", r.BeanPaths["UserService"])
	}

	// Absent maps stay nil rather than becoming an empty non-nil map.
	empty := Resolve(&JSON{}, "/proj")
	if empty.Mappings != nil {
		t.Errorf("expected nil Mappings when config has none, got %v", empty.Mappings)
	}

	if empty.BeanPaths != nil {
		t.Errorf("expected nil BeanPaths when config has none, got %v", empty.BeanPaths)
	}
}

func TestResolve_ComponentResolversFiltering(t *testing.T) {
	cfg := &JSON{
		ComponentResolvers: []Resolver{
			{Match: "getService(\"$1\")", Resolve: "services.$1", Prefix: "getService"}, // valid
			{Match: "", Resolve: "services.Foo", Prefix: "foo"},                         // missing match — dropped
			{Match: "getFoo()", Resolve: "", Prefix: "getFoo"},                          // missing resolve — dropped
		},
	}

	r := Resolve(cfg, "/proj")

	if len(r.ComponentResolvers) != 1 {
		t.Fatalf("expected only the valid resolver to survive filtering, got %d", len(r.ComponentResolvers))
	}

	if r.ComponentResolvers[0].Prefix != "getService" {
		t.Errorf("expected the valid resolver to survive, got %+v", r.ComponentResolvers[0])
	}
}

func TestJavaStubResolver_Empty(t *testing.T) {
	r := JavaStubResolver("")
	if r.Match != "" {
		t.Errorf("expected zero-value Resolver when javaStubsPath is empty, got %+v", r)
	}
}

func TestJavaStubResolver_ResolvesCreateObjectJava(t *testing.T) {
	r := JavaStubResolver("acmeweb.packages.acme.javastubs")

	if r.Prefix != "createObject" {
		t.Errorf("expected Prefix %q, got %q", "createObject", r.Prefix)
	}

	captures, ok := r.Matcher.Match(`createObject('java', 'java.security.Signature')`)
	if !ok {
		t.Fatalf("expected the matcher to match createObject('java', 'java.security.Signature')")
	}

	if len(captures) != 1 || captures[0] != "java.security.Signature" {
		t.Errorf("expected captured class name %q, got %q", "java.security.Signature", captures)
	}

	got := strings.ReplaceAll(r.Resolve, "$1", captures[0])
	if got != "acmeweb.packages.acme.javastubs.java.security.Signature" {
		t.Errorf("expected resolved path %q, got %q", "acmeweb.packages.acme.javastubs.java.security.Signature", got)
	}
}

// TestResolve_JavaStubsPathAppendsSynthesizedResolver verifies javaStubsPath
// produces a componentResolver alongside any hand-written ones, so a project
// doesn't have to choose between the two.
func TestResolve_JavaStubsPathAppendsSynthesizedResolver(t *testing.T) {
	cfg := &JSON{
		ComponentResolvers: []Resolver{
			{Match: "getService(\"$1\")", Resolve: "services.$1", Prefix: "getService"},
		},
		JavaStubsPath: "acmeweb.packages.acme.javastubs",
	}

	r := Resolve(cfg, "/proj")

	if len(r.ComponentResolvers) != 2 {
		t.Fatalf("expected 2 resolvers (1 configured + 1 synthesized), got %d: %+v", len(r.ComponentResolvers), r.ComponentResolvers)
	}

	last := r.ComponentResolvers[len(r.ComponentResolvers)-1]
	if last.Prefix != "createObject" {
		t.Errorf("expected synthesized java stub resolver appended last, got %+v", last)
	}
}

func TestResolve_PropertyResolversFiltering(t *testing.T) {
	cfg := &JSON{
		PropertyResolvers: []PropResolver{
			{Match: "$1", Resolve: "services.$1", Attribute: "inject"}, // valid
			{Match: "$1", Resolve: "services.$1", Attribute: ""},       // missing attribute — dropped
			{Match: "", Resolve: "services.$1", Attribute: "inject"},   // missing match — dropped
			{Match: "$1", Resolve: "", Attribute: "inject"},            // missing resolve — dropped
		},
	}

	r := Resolve(cfg, "/proj")

	if len(r.PropertyResolvers) != 1 {
		t.Fatalf("expected only the fully-populated resolver to survive filtering, got %d", len(r.PropertyResolvers))
	}
}

func TestResolve_LintingDefault(t *testing.T) {
	if r := Resolve(&JSON{}, "/proj"); r.Linting {
		t.Error("expected Linting false when Linting section is absent")
	}

	enabled := Resolve(&JSON{Linting: &Linting{Enabled: new(true)}}, "/proj")
	if !enabled.Linting {
		t.Error("expected Linting true when explicitly enabled")
	}

	disabled := Resolve(&JSON{Linting: &Linting{Enabled: new(false)}}, "/proj")
	if disabled.Linting {
		t.Error("expected Linting false when explicitly disabled")
	}
}

func TestResolve_CompletionsDefaults(t *testing.T) {
	r := Resolve(&JSON{}, "/proj")
	if !r.TagSnippets || !r.FunctionSnippets || !r.GlobalFunctionResolution {
		t.Errorf("expected all completions to default true when section is absent, got %+v", r)
	}

	// An empty block states nothing, so the defaults still apply. This used to
	// mean all-false, because the fields were plain bools and a block that was
	// present could not be told apart from one that set every field to false.
	empty := Resolve(&JSON{Completions: &Completions{}}, "/proj")
	if !empty.TagSnippets || !empty.FunctionSnippets || !empty.GlobalFunctionResolution {
		t.Errorf("an empty completions block should state nothing, got %+v", empty)
	}

	// Turning one off leaves the other two alone. As plain bools it did not:
	// naming any single setting switched off the two it did not name, so
	// {"tagSnippets": false} also disabled global function resolution.
	one := Resolve(&JSON{Completions: &Completions{TagSnippets: new(false)}}, "/proj")
	if one.TagSnippets {
		t.Error("an explicit tagSnippets:false was not respected")
	}

	if !one.FunctionSnippets || !one.GlobalFunctionResolution {
		t.Errorf("turning off tagSnippets also turned off its neighbours: %+v", one)
	}

	// And each can still be turned off explicitly.
	off := Resolve(&JSON{Completions: &Completions{
		TagSnippets:              new(false),
		FunctionSnippets:         new(false),
		GlobalFunctionResolution: new(false),
	}}, "/proj")
	if off.TagSnippets || off.FunctionSnippets || off.GlobalFunctionResolution {
		t.Errorf("explicit all-false completions were not respected, got %+v", off)
	}
}

func TestResolve_FormattingAbsentIsTheDocumentedDefaults(t *testing.T) {
	// An absent "formatting" section resolves to the same defaults an unset key
	// in a present one does (Enabled stays false: the capability is opt-in). The
	// zero value it used to resolve to left the whitespace-only guard off for a
	// caller that formatted without checking Enabled, and disagreed with what
	// the command line reads.
	r := Resolve(&JSON{}, "/proj")

	if r.Formatting != DefaultResolvedFormatting() {
		t.Errorf("absent formatting resolved to %+v, want the defaults %+v", r.Formatting, DefaultResolvedFormatting())
	}

	if r.Formatting.Enabled {
		t.Error("expected Formatting.Enabled false when section is absent")
	}

	if !r.Formatting.WhitespaceOnly {
		t.Error("the whitespace-only guard must default on")
	}
}

func TestResolve_FormattingPresentAppliesFieldDefaults(t *testing.T) {
	// When the section IS present but individual pointer fields are nil, those specific
	// fields fall back to their documented defaults.
	r := Resolve(&JSON{Formatting: &Formatting{Enabled: new(true)}}, "/proj")

	if !r.Formatting.Enabled {
		t.Error("expected Enabled to reflect the explicit true")
	}

	if !r.Formatting.SelfCloseTags {
		t.Error("expected SelfCloseTags to default true")
	}

	if !r.Formatting.WhitespaceOnly {
		t.Error("expected WhitespaceOnly to default true")
	}

	if r.Formatting.QueryFormat {
		t.Error("expected QueryFormat to default false")
	}

	if r.Formatting.LineWidth != 100 {
		t.Errorf("expected LineWidth to default 100, got %d", r.Formatting.LineWidth)
	}

	if r.Formatting.AttrBreakThreshold != 4 {
		t.Errorf("expected AttrBreakThreshold to default 4, got %d", r.Formatting.AttrBreakThreshold)
	}

	if r.Formatting.IndentWidth != 4 {
		t.Errorf("expected IndentWidth to default 4, got %d", r.Formatting.IndentWidth)
	}

	// Explicit values override the defaults.
	falseVal := false
	width := 120
	r2 := Resolve(&JSON{Formatting: &Formatting{
		SelfCloseTags: &falseVal,
		LineWidth:     &width,
	}}, "/proj")

	if r2.Formatting.SelfCloseTags {
		t.Error("expected explicit SelfCloseTags=false to override the default")
	}

	if r2.Formatting.LineWidth != 120 {
		t.Errorf("expected explicit LineWidth=120 to override the default, got %d", r2.Formatting.LineWidth)
	}
}

// TestResolve_AnchoredSurvivesJSONAndResolve checks the `anchored` flag decodes from
// .cfmleditor.json and is still set after Resolve, which rebuilds the resolver list.
// A dropped flag here reverts the resolver to unanchored matching silently — the
// resolver keeps working, it just starts claiming expressions it should not.
func TestResolve_AnchoredSurvivesJSONAndResolve(t *testing.T) {
	var cfg JSON

	raw := `{"componentResolvers":[
		{"match":"document","resolve":"app.document","prefix":"document","anchored":true},
		{"match":"getFoo()","resolve":"app.foo","prefix":"getFoo"}
	]}`

	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	r := Resolve(&cfg, "/proj")

	if len(r.ComponentResolvers) != 2 {
		t.Fatalf("expected both resolvers to survive filtering, got %d", len(r.ComponentResolvers))
	}

	if !r.ComponentResolvers[0].Anchored {
		t.Error("expected anchored:true to survive Resolve")
	}

	if r.ComponentResolvers[1].Anchored {
		t.Error("expected a resolver without the field to default to unanchored")
	}
}

// TestLintMinSeverityReachesResolved is the config half of the hop chain a
// `linting.minSeverity` crosses. The daemon and server halves are covered
// reflectively by TestSettingsFromFillsEveryField and
// TestSettingsApplyCoversEveryField.
func TestLintMinSeverityReachesResolved(t *testing.T) {
	r := Resolve(&JSON{Linting: &Linting{Enabled: new(true), MinSeverity: "WARNING"}}, "/proj")
	if r.LintMinSeverity != "WARNING" {
		t.Errorf("LintMinSeverity = %q, want WARNING", r.LintMinSeverity)
	}

	// Unset is the default, and means no floor rather than an error.
	if r := Resolve(&JSON{Linting: &Linting{Enabled: new(true)}}, "/proj"); r.LintMinSeverity != "" {
		t.Errorf("an unset minSeverity should resolve to %q, got %q", "", r.LintMinSeverity)
	}
}

// TestLintingEnabledSurvivesAMinSeverityOnlyOverride is why Linting.Enabled is a
// pointer. The block used to be replaced wholesale, which was equivalent while
// `enabled` was its only key: a child config tuning only the severity floor
// would have carried a zero-valued `enabled` along with it and switched linting
// off while appearing to configure it.
func TestLintingEnabledSurvivesAMinSeverityOnlyOverride(t *testing.T) {
	base := &JSON{Linting: &Linting{Enabled: new(true)}}
	over := &JSON{Linting: &Linting{MinSeverity: "ERROR"}}

	got := Merge(base, over)

	if got.Linting == nil || !BoolDefault(got.Linting.Enabled, false) {
		t.Error("base's enabled:true should survive an override that only sets minSeverity")
	}

	if got.Linting.MinSeverity != "ERROR" {
		t.Errorf("MinSeverity = %q, want over's ERROR", got.Linting.MinSeverity)
	}
}

func TestResolveWorkspaceFoldersAndIndexGlobs(t *testing.T) {
	r := Resolve(&JSON{
		WorkspacePaths:      []string{".", "../shared-lib", "/abs/vendor"},
		WorkspaceIndexGlobs: []string{"shared-lib/**/*.cfc", "vendor", "nowhere/**/*.cfc"},
	}, "/proj/app")

	wantFolders := []string{"/proj/app", "/proj/shared-lib", "/abs/vendor"}
	if !slices.Equal(toSlash(r.WorkspaceFolders), wantFolders) {
		t.Errorf("WorkspaceFolders = %v, want %v", r.WorkspaceFolders, wantFolders)
	}

	wantGlobs := []string{"/proj/shared-lib/**/*.cfc", "/abs/vendor"}
	if !slices.Equal(toSlash(r.IndexGlobs), wantGlobs) {
		t.Errorf("IndexGlobs = %v, want %v (a glob naming no workspace folder is dropped)", r.IndexGlobs, wantGlobs)
	}
}

// toSlash is paths with forward slashes, to compare a resolved path with one
// written POSIX-style on any platform.
func toSlash(paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = filepath.ToSlash(p)
	}

	return out
}

// CFML writes a mapping "/models"; one written so in .clif.json was matched by
// no component path.
func TestAMappingMayStartWithASlash(t *testing.T) {
	dir := t.TempDir()

	got := Resolve(&JSON{Mappings: map[string]string{"/models": "a", "lib/": "b", "/": "c", "/both": "d", "both": "e", "/deep/er": "f"}}, dir).Mappings
	want := map[string]string{"models": "a", "lib": "b", "": "c", "both": "e", "deep/er": "f"}

	if len(got) != len(want) {
		t.Errorf("mappings = %v", got)
	}

	for name, sub := range want {
		if got[name] != filepath.Join(dir, sub) {
			t.Errorf("mapping %q = %q, want %s", name, got[name], sub)
		}
	}
}
