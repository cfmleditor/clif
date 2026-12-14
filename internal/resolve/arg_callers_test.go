package resolve

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/config"
	"github.com/cfmleditor/clif/internal/index"
	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/vfs"
)

func cfmlFilesIn(t *testing.T, dir string) []string {
	t.Helper()

	var out []string

	err := filepath.WalkDir(dir, func(p string, _ os.DirEntry, err error) error {
		if err == nil && (strings.HasSuffix(p, ".cfc") || strings.HasSuffix(p, ".cfm")) {
			out = append(out, p)
		}

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	return out
}

// TestAnUntypedArgumentHoldsWhatEveryCallerPasses: an argument with no type is
// the component every call of its function passes, as alternatives when they
// differ. A caller that omits it says nothing; one whose receiver or expression
// cannot be typed leaves it untyped. Without the files to search it is off.
func TestAnUntypedArgumentHoldsWhatEveryCallerPasses(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"models/Item.cfc":  `component { function useItM(){} function mixedItem(){} function openM(){} function skipM(){} function inheritedM(){} function forwardedM(){} function conditionalM(){} function siblingM(){} function afterM(){} }`,
		"models/Other.cfc": `component { function mixedOther(){} }`,
		"svc/Base.cfc":     `component { function inherited( required thing ){ arguments.thing.inheritedM(); } }`,
		"svc/Svc.cfc": `component extends="Base" {
function useIt( required thing ){ arguments.thing.useItM(); arguments.thing.nope(); }
function useMixed( required thing ){ arguments.thing.mixedItem(); arguments.thing.mixedOther(); }
function useOpen( required thing ){ arguments.thing.openM(); }
function useSkip( required thing, extra ){ arguments.thing.skipM(); }
function useForwarded( required thing ){ arguments.thing.forwardedM(); }
function useConditional( required thing ){ arguments.thing.conditionalM(); }
function useSibling( required thing ){ arguments.thing.siblingM(); }
function useAfter( required thing ){ arguments.thing.afterM(); }
function callers(){
	var a = new models.Item();
	var forwarded = a;
	useIt( a );
	useForwarded( forwarded );
	if (runtime()) {
		var conditional = a;
	}
	useConditional( conditional );
	if (first()) {
		var sibling = a;
	}
	if (second()) {
		useSibling( sibling );
	}
	useAfter( after );
	var after = a;
	useIt(
		thing = new models.Item()
	);
	useMixed( new models.Item() );
	useMixed( thing = new models.Other() );
	useSkip( a );
	useSkip();
	useOpen( a );
	super.inherited( a );
}
}`,
		"callers/Elsewhere.cfc": `component { function go( x ){ x.useOpen( new models.Other() ); } }`,
	})

	got := reasonsWith(t, &Resolver{InferArgsFiles: cfmlFilesIn(t, dir)}, dir, "svc/Svc.cfc")

	for _, k := range []string{"arguments.thing.useItM", "arguments.thing.mixedItem", "arguments.thing.mixedOther", "arguments.thing.skipM", "arguments.thing.forwardedM"} {
		if got[k] != "" {
			t.Errorf("%s: %q, want it resolved", k, got[k])
		}
	}

	for _, k := range []string{"arguments.thing.conditionalM", "arguments.thing.siblingM", "arguments.thing.afterM"} {
		if !strings.Contains(got[k], "no component ref") {
			t.Errorf("%s was typed without a reaching straight-line assignment: %q", k, got[k])
		}
	}

	if !strings.Contains(got["arguments.thing.nope"], "method 'nope' not found in") {
		t.Errorf("useIt's argument is not an Item: %q", got["arguments.thing.nope"])
	}

	if !strings.Contains(got["arguments.thing.openM"], "no component ref") {
		t.Errorf("useOpen was typed despite a caller on an untyped receiver: %q", got["arguments.thing.openM"])
	}

	inherited := reasonsWith(t, &Resolver{InferArgsFiles: cfmlFilesIn(t, dir)}, dir, "svc/Base.cfc")
	if inherited["arguments.thing.inheritedM"] != "" {
		t.Errorf("a super. call is not a caller: %q", inherited["arguments.thing.inheritedM"])
	}

	off := reasonsWith(t, &Resolver{}, dir, "svc/Svc.cfc")
	if !strings.Contains(off["arguments.thing.useItM"], "no component ref") {
		t.Errorf("inference ran with no files to search: %q", off["arguments.thing.useItM"])
	}
}

func TestCallerAliasesRequireCompleteStraightLineProof(t *testing.T) {
	for _, tc := range []struct {
		name, body, padding string
	}{
		{"unbraced if", "if (runtime())\nvar forwarded = a;\nuseForwarded(forwarded);", ""},
		{"unbraced loop", "while (runtime())\nvar forwarded = a;\nuseForwarded(forwarded);", ""},
		{"unbraced else", "if (runtime()) {} else\nvar forwarded = a;\nuseForwarded(forwarded);", ""},
		{"exhausted sibling paths", "if (first()) {\nvar forwarded = a;\n}\nif (second()) {\nuseForwarded(forwarded);\n}", strings.Repeat("work();\n", 1100)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{
				"Item.cfc": `component { function ready(){} }`,
				"Svc.cfc": `component {
function useForwarded(thing) { arguments.thing.ready(); }
function callers() {
var a = new Item();
` + tc.body + "\n" + tc.padding + `
}
}`,
			})

			got := reasonsWith(t, &Resolver{InferArgsFiles: cfmlFilesIn(t, dir)}, dir, "Svc.cfc")
			if reason, exists := got["arguments.thing.ready"]; !exists || !strings.Contains(reason, "no component ref") {
				t.Fatalf("alias resolved without complete straight-line proof: %v", got)
			}
		})
	}
}

func TestCallerAliasesAreNotLimitedByTheRestOfTheFile(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Item.cfc": `component { function ready(){} }`,
		"Svc.cfc": `component {
function unrelated() {
` + strings.Repeat("work();\n", 1100) + `}
function useForwarded(thing) { arguments.thing.ready(); }
function callers() {
var a = new Item();
var forwarded = a;
useForwarded(forwarded);
}
}`,
	})

	got := reasonsWith(t, &Resolver{InferArgsFiles: cfmlFilesIn(t, dir)}, dir, "Svc.cfc")
	if reason := got["arguments.thing.ready"]; reason != "" {
		t.Fatalf("a large function elsewhere in the file withheld the alias: %q", reason)
	}
}

// TestACallerPlacedByTheParseIsACaller: Masa's
// `$.getBean( "userManager" ).update( … )` has an untyped variable and a
// receiver the parse already resolved through the getBean resolver, as a
// chained `new Svc()` has none at all. Reading only the variable left such a
// caller unplaced, which withheld the argument for every function sharing
// its name; a caller placed on another component was dismissed although it
// is a call of this one.
func TestACallerPlacedByTheParseIsACaller(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Item.cfc": `component { function ready(){} }`,
		"Svc.cfc":  `component { function use( thing ){ arguments.thing.ready(); } }`,
		"A.cfc":    `component { function run(){ $.getBean( "Svc" ).use( new Item() ); } }`,
		"B.cfc":    `component { function run(){ new Svc().use( new Item() ); } }`,
	})

	getBean := func() []parser.Resolver {
		return []parser.Resolver{{Match: `(?i)(?:^|\.)getBean\(\s*["']([A-Za-z_][\w.]*)["']\s*\)$`, Resolve: "$1", Prefix: "getBean"}}
	}

	got := reasonsWith(t, &Resolver{InferArgsFiles: cfmlFilesIn(t, dir), Resolvers: getBean()}, dir, "Svc.cfc")
	expectReasons(t, got, map[string]string{"arguments.thing.ready": ""})

	// The same caller passing something untyped still withholds it.
	writeFiles(t, dir, map[string]string{"C.cfc": `component { function run( x ){ $.getBean( "Svc" ).use( x ); } }`})

	got = reasonsWith(t, &Resolver{InferArgsFiles: cfmlFilesIn(t, dir), Resolvers: getBean()}, dir, "Svc.cfc")
	if !strings.Contains(got["arguments.thing.ready"], "no component ref") {
		t.Errorf("a placed caller passing an untyped value was ignored: %q", got["arguments.thing.ready"])
	}
}

// TestADollarNamedFunctionsCallersAreFound: Wheels names its internals with a
// leading $, and the caller index read `$build(` as a call to build, so such a
// function's untyped argument was never typed by what its callers pass.
func TestADollarNamedFunctionsCallersAreFound(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Item.cfc": `component { function go(){} }`,
		"Svc.cfc": `component {
function $use( required thing ){ arguments.thing.go(); arguments.thing.nope(); }
function callers(){ $use( new Item() ); }
}`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{InferArgsFiles: cfmlFilesIn(t, dir)}, dir, "Svc.cfc"), map[string]string{
		"arguments.thing.go":   "",
		"arguments.thing.nope": "method 'nope' not found in Item",
		"$use":                 "",
	})
}

// TestACallOnWhatCannotBeTheComponentIsNotACaller: Mura's settingsDAO.update(bean)
// shares its name with MessageDigest's md.update() and with a plugin's
// pluginCFC.update(), and neither receiver could be typed, so the DAO's
// argument was never inferred. A Java object is never a component, and a
// component built from a computed path ending in a literal file name is that
// file — unless a file of that name extends the declaring component.
func TestACallOnWhatCannotBeTheComponentIsNotACaller(t *testing.T) {
	files := map[string]string{
		"Item.cfc": `component { function go(){} }`,
		"DAO.cfc":  `component { function update( required bean ){ arguments.bean.go(); } }`,
		"Mgr.cfc": `component {
function save(){ var d = new DAO(); d.update( new Item() ); }
function sha(){
	var md = createObject("java", "java.security.MessageDigest").getInstance("SHA-1");
	md.update( 1 );
}
function plugins( dir ){
	var p = createObject("component", "plugins.#dir#.plugin");
	p.update( 1 );
}
}`,
	}

	dir := t.TempDir()
	writeFiles(t, dir, files)
	expectReasons(t, reasonsWith(t, &Resolver{InferArgsFiles: cfmlFilesIn(t, dir)}, dir, "DAO.cfc"), map[string]string{
		"arguments.bean.go": "",
	})

	// A plugin.cfc that extends the DAO could be the receiver.
	files["plugins/x/plugin.cfc"] = `component extends="DAO" {}`

	dir = t.TempDir()
	writeFiles(t, dir, files)

	if got := reasonsWith(t, &Resolver{InferArgsFiles: cfmlFilesIn(t, dir)}, dir, "DAO.cfc")["arguments.bean.go"]; got == "" {
		t.Errorf("typed although a plugin.cfc extending the DAO may be the receiver")
	}
}

// TestAnArgumentPassedAsThisIsTheCallersComponent: Mura's contentRenderer
// hands itself to its utility, `utility.f( this )`, and the utility's
// `arguments.renderer` was untyped. `this` is the calling component, or a
// component extending it, as a theme's renderer does.
func TestAnArgumentPassedAsThisIsTheCallersComponent(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Renderer.cfc":      `component { function own(){} function go(){ new Utility().f( this ); } }`,
		"ThemeRenderer.cfc": `component extends="Renderer" { function themed(){} }`,
		"Utility.cfc":       `component { function f( required renderer ){ arguments.renderer.own(); arguments.renderer.themed(); arguments.renderer.nope(); } }`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{InferArgsFiles: cfmlFilesIn(t, dir)}, dir, "Utility.cfc"), map[string]string{
		"arguments.renderer.own":    "",
		"arguments.renderer.themed": "",
	})

	if got := reasonsWith(t, &Resolver{InferArgsFiles: cfmlFilesIn(t, dir)}, dir, "Utility.cfc")["arguments.renderer.nope"]; !strings.Contains(got, "not found") {
		t.Errorf("arguments.renderer.nope: %q, want a method not found", got)
	}
}

// TestACallerTypedByAResolverIsPlaced: Mura's admin pages call
// `$.dspObjects( … )`, and `$` is a MuraScope only by the mura preset's
// resolver on the variable name. The MuraScope has no dspObjects of its own —
// its onMissingMethod hands the call to the renderer — so the page does not
// call the utility's dspObjects, whose renderer argument is then what its one
// real caller passes. Placing the receiver by the receiver lookup alone left
// the page's call unplaceable, and the argument untyped.
func TestACallerTypedByAResolverIsPlaced(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"mura/MuraScope.cfc": `component { function onMissingMethod( name, args ) {} }`,
		"mura/Renderer.cfc": `component {
	variables.util = new Util();
	function dspObjects( columnid ) {
		arguments.renderer = this;
		return variables.util.dspObjects( argumentCollection = arguments );
	}
	function own() {}
}`,
		"mura/Util.cfc": `component {
	function dspObjects( renderer ) { arguments.renderer.own(); }
}`,
		"admin/page.cfm": `<cfoutput>#$.dspObjects( columnid = 1 )#</cfoutput>`,
	})

	r := &Resolver{
		InferArgsFiles: cfmlFilesIn(t, dir),
		Resolvers:      []parser.Resolver{{Match: "$", Resolve: "mura.MuraScope", Prefix: "$"}},
	}

	expectReasons(t, reasonsWith(t, r, dir, "mura/Util.cfc"), map[string]string{
		"arguments.renderer.own": "",
	})
}

// TestADeclarationIsNotTheCallOnItsLine: `function dspObjects() {
// variables.util.dspObjects( renderer = this ); }` written on one line holds
// the function's name twice, and reading the first as the call found no
// argument there, so the caller passed nothing.
func TestADeclarationIsNotTheCallOnItsLine(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Renderer.cfc": `component {
	variables.util = new Util();
	function dspObjects() { variables.util.dspObjects( renderer = this ); }
	function own() {}
}`,
		"Util.cfc": `component { function dspObjects( renderer ) { arguments.renderer.own(); } }`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{InferArgsFiles: cfmlFilesIn(t, dir)}, dir, "Util.cfc"), map[string]string{
		"arguments.renderer.own": "",
	})
}

// Common names must spend the caller budget on their resolved owner, not on
// unrelated methods or lexical matches. Unknown receivers still veto inference.
func TestArgumentCallerBudgetUsesOwnership(t *testing.T) {
	for _, unknown := range []bool{false, true} {
		t.Run(fmt.Sprint("unknown=", unknown), func(t *testing.T) {
			dir := t.TempDir()

			files := map[string]string{
				"Item.cfc":   `component { function ready(){} }`,
				"DAO.cfc":    `component { function update(bean){ arguments.bean.ready(); arguments.bean.missing(); } }`,
				"Caller.cfc": `component { function run(){ new DAO().update(new Item()); } }`,
				"Other.cfc":  `component { function update(bean){} }`,
			}
			for i := range 61 {
				files[fmt.Sprintf("noise/N%d.cfc", i)] = `component { function run(){ new Other().update("not a bean"); } }`
			}

			if unknown {
				files["Unknown.cfc"] = `component { function run(x){ x.update(new Item()); } }`
			}

			writeFiles(t, dir, files)

			got := reasonsWith(t, &Resolver{InferArgsFiles: cfmlFilesIn(t, dir), CallerInferenceLimits: config.CallerInferenceLimits{MaxCallerFiles: 1}}, dir, "DAO.cfc")
			if unknown {
				if !strings.Contains(got["arguments.bean.ready"], "no component ref") {
					t.Fatalf("unknown caller was ignored: %v", got)
				}
			} else {
				expectReasons(t, got, map[string]string{"arguments.bean.ready": "", "arguments.bean.missing": "method 'missing' not found in Item"})
			}
		})
	}
}

func TestArgumentInferenceBeyondFormerLimits(t *testing.T) {
	for _, kind := range []string{"candidates", "owners", "sites", "constructors", "late unknown"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string]string{
				"Item.cfc":   `component { function ready(){} }`,
				"DAO.cfc":    `component { function update(bean){ arguments.bean.ready(); } }`,
				"Caller.cfc": `component { function run(){ new DAO().update(new Item()); } }`,
			}

			switch kind {
			case "candidates":
				for i := range 513 {
					files[fmt.Sprintf("noise/N%d.cfc", i)] = `component { /* update( */ }`
				}
			case "owners":
				for i := range 61 {
					files[fmt.Sprintf("noise/N%d.cfc", i)] = `component { function run(){ new DAO().update(); } }`
				}
			case "sites":
				files["Caller.cfc"] = `component { function run(){` + strings.Repeat(`new DAO().update(new Item());`, 41) + `} }`
			case "constructors":
				files["DAO.cfc"] = `component { function init(bean){ arguments.bean.ready(); arguments.bean.missing(); } }`

				files["Caller.cfc"] = `component { function run(){ new DAO(new Item()); } }`
				for i := range 65 {
					files[fmt.Sprintf("noise/N%d.cfc", i)] = `component { function run(){ new DAO(new Item()); } }`
				}
			case "late unknown":
				files["Caller.cfc"] = `component { function run(x){` + strings.Repeat(`new DAO().update(new Item());`, 41) + `new DAO().update(x); } }`
			}

			writeFiles(t, dir, files)

			got := reasonsWith(t, &Resolver{InferArgsFiles: cfmlFilesIn(t, dir)}, dir, "DAO.cfc")
			if kind == "late unknown" {
				if !strings.Contains(got["arguments.bean.ready"], "no component ref") {
					t.Fatalf("late unknown value was ignored: %v", got)
				}
			} else {
				if got["arguments.bean.ready"] != "" {
					t.Fatalf("%s still prevents inference: %v", kind, got)
				}

				if kind == "constructors" && !strings.Contains(got["arguments.bean.missing"], "not found") {
					t.Fatalf("constructor inference did not check missing method: %v", got)
				}
			}
		})
	}
}

func TestOptionalCallerInferenceLimits(t *testing.T) {
	for _, kind := range []string{"candidates", "owners", "sites", "constructors", "constructor sites", "unlimited"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string]string{
				"Item.cfc":   `component { function ready(){} }`,
				"DAO.cfc":    `component { function update(bean){ arguments.bean.ready(); } }`,
				"Caller.cfc": `component { function run(){ new DAO().update(new Item()); new DAO().update(new Item()); } }`,
				"Other.cfc":  `component { /* update( */ }`,
			}
			limits := config.CallerInferenceLimits{}

			switch kind {
			case "candidates":
				limits.MaxCandidateFiles = 1
			case "owners":
				limits.MaxCallerFiles = 1
				files["Second.cfc"] = `component { function run(){ new DAO().update(new Item()); } }`
			case "sites":
				limits.MaxCallSites = 1
			case "constructors", "constructor sites":
				files["DAO.cfc"] = `component { function init(bean){ arguments.bean.ready(); } }`
				files["Caller.cfc"] = `component { function run(){ new DAO(new Item()); new DAO(new Item()); } }`
				files["Second.cfc"] = `component { function run(){ new DAO(new Item()); } }`

				if kind == "constructors" {
					limits.MaxConstructorFiles = 1
				} else {
					limits.MaxCallSites = 1
				}
			case "unlimited":
				limits = config.CallerInferenceLimits{MaxCandidateFiles: -1, MaxCallerFiles: -1, MaxCallSites: -1, MaxConstructorFiles: -1}
			}

			writeFiles(t, dir, files)

			got := reasonsWith(t, &Resolver{InferArgsFiles: cfmlFilesIn(t, dir), CallerInferenceLimits: limits}, dir, "DAO.cfc")["arguments.bean.ready"]
			if kind == "unlimited" {
				if got != "" {
					t.Fatalf("nonpositive limits prevented inference: %s", got)
				}
			} else if !strings.Contains(got, "no component ref") {
				t.Fatalf("%s limit did not withhold inference: %s", kind, got)
			}
		})
	}
}

func TestUnknownReceiverWithoutTheArgumentDoesNotBlockInference(t *testing.T) {
	for _, passed := range []bool{false, true} {
		t.Run(fmt.Sprint("passed=", passed), func(t *testing.T) {
			dir := t.TempDir()

			unknown := `x.use();`
			if passed {
				unknown = `x.use(argumentCollection=runtimeValues);`
			}

			writeFiles(t, dir, map[string]string{
				"Item.cfc":    `component {function ready(){}}`,
				"Service.cfc": `component {function use(bean){arguments.bean.ready();arguments.bean.missing();}}`,
				"Caller.cfc":  `component {function run(x){new Service().use(new Item());` + unknown + `}}`,
			})

			got := reasonsWith(t, &Resolver{InferArgsFiles: cfmlFilesIn(t, dir)}, dir, "Service.cfc")
			if passed {
				if !strings.Contains(got["arguments.bean.ready"], "no component ref") {
					t.Fatalf("unknown collection did not block: %v", got)
				}
			} else {
				expectReasons(t, got, map[string]string{"arguments.bean.ready": "", "arguments.bean.missing": "method 'missing' not found in Item"})
			}
		})
	}
}

func TestCallerInferenceDoesNotTreatRuntimeComponentNameAsLiteral(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Service.cfc": `component {function use(target){arguments.target.ready();}}`,
		"Caller.cfc": `component {function make(name){
   try {var bundle=createObject("component","#arguments.name#");} catch(any e){rethrow;}
   return bundle;
  } function run(name,x){
   var target=make(name);
   var service=new Service();
   service.use(target);
   x.use();
  }}`,
	})

	got := reasonsWith(t, &Resolver{InferArgsFiles: cfmlFilesIn(t, dir)}, dir, "Service.cfc")["arguments.target.ready"]
	if strings.Contains(got, "#") || strings.Contains(got, "does not exist") {
		t.Fatalf("runtime name was inferred as a literal component: %s", got)
	}

	if got != "" {
		t.Fatalf("dynamic runtime component was not propagated as $any: %s", got)
	}
}

func TestChainedUnknownCallOmittingArgumentDoesNotVeto(t *testing.T) {
	for _, supplied := range []bool{false, true} {
		t.Run(strconv.FormatBool(supplied), func(t *testing.T) {
			dir := t.TempDir()

			args := ""
			if supplied {
				args = "bean=unknownValue"
			}

			writeFiles(t, dir, map[string]string{
				"Item.cfc":    `component {function ready(){}}`,
				"Service.cfc": `component {function use(bean){arguments.bean.ready();arguments.bean.missing();}}`,
				"Caller.cfc":  `component {function run(x){new Service().use(new Item());x.getStats().setLockID(1).use(` + args + `);}}`,
			})

			got := reasonsWith(t, &Resolver{InferArgsFiles: cfmlFilesIn(t, dir)}, dir, "Service.cfc")
			if supplied {
				if !strings.Contains(got["arguments.bean.ready"], "no component ref") {
					t.Fatalf("unknown supplied chain was ignored: %v", got)
				}
			} else {
				expectReasons(t, got, map[string]string{"arguments.bean.ready": "", "arguments.bean.missing": "method 'missing' not found in Item"})
			}
		})
	}
}

// callerIndexFixture writes three files calling helper() and returns them.
func callerIndexFixture(t *testing.T) []string {
	t.Helper()

	dir := t.TempDir()

	var files []string

	for i, body := range []string{"helper();", "x = helper( 1 );", "other();"} {
		p := filepath.Join(dir, fmt.Sprintf("f%d.cfm", i))
		if err := os.WriteFile(p, []byte("<cfscript>"+body+"</cfscript>"), 0o600); err != nil {
			t.Fatal(err)
		}

		files = append(files, p)
	}

	return files
}

// Every worker asking for callers before the index existed built it itself,
// reading every file: the code map's scan of acmeweb spent 58% of its CPU on
// that. It is built once however many ask at the same time.
func TestTheCallerIndexIsBuiltOnce(t *testing.T) {
	files := callerIndexFixture(t)
	cfs := newCountingFS()
	r := &Resolver{FS: cfs, Index: index.New(), InferArgsFiles: files}

	var wg sync.WaitGroup

	for range 32 {
		wg.Go(func() { _ = r.callerFiles("helper") })
	}

	wg.Wait()

	for _, f := range files {
		if n := cfs.count(f); n != 1 {
			t.Errorf("%s read %d times, want once", filepath.Base(f), n)
		}
	}

	if got := r.callerFiles("helper"); len(got) != 2 {
		t.Errorf("callerFiles(helper) = %v, want the two files calling it", got)
	}
}

// Resolvers searching the same files share one index: a workspace of eleven
// configs built the same one eleven times.
func TestShareCallerIndexBuildsOneForEveryResolver(t *testing.T) {
	files := callerIndexFixture(t)
	cfs := newCountingFS()
	a := &Resolver{FS: cfs, Index: index.New(), InferArgsFiles: files}
	b := &Resolver{FS: cfs, Index: index.New(), InferArgsFiles: files}

	ShareCallerIndex([]*Resolver{a, b})

	if got, want := b.callerFiles("helper"), a.callerFiles("helper"); !slices.Equal(got, want) || len(got) != 2 {
		t.Errorf("callers of helper: %v and %v, want the same two files", want, got)
	}

	for _, f := range files {
		if n := cfs.count(f); n != 1 {
			t.Errorf("%s read %d times, want once for both resolvers", filepath.Base(f), n)
		}
	}
}

// A caller passing `new Repo().one()` passes what one() returns, not a
// Repo: the construction is only the receiver of the call that follows it.
// The argument was typed as Repo, so its calls were checked against Repo.
func TestAnArgumentPassedAsACallOnAConstructionIsWhatTheCallReturns(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"models/User.cfc": `component { function save(){} }`,
		"models/Repo.cfc": `component { models.User function one(){ return new models.User(); } function fetch(){} }`,
		"svc/Svc.cfc": `component {
function use( required item ){ arguments.item.save(); arguments.item.fetch(); }
function callers(){ use( new models.Repo().one() ); }
}`,
	})

	got := reasonsWith(t, &Resolver{InferArgsFiles: cfmlFilesIn(t, dir)}, dir, "svc/Svc.cfc")

	expectReasons(t, got, map[string]string{
		"arguments.item.save":  "",
		"arguments.item.fetch": "method 'fetch' not found in User",
	})
}

// A local that only aliases an argument is what the argument holds:
// `var it = arguments.item` then `it.fetch()` is checked against what every
// caller passes. It is asked last, after every other rule, as the
// argument's own inference is.
func TestALocalAliasOfAnArgumentIsWhatItsCallersPass(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"models/User.cfc": `component { function save(){} }`,
		"svc/Svc.cfc": `component {
function use( required item ){
	var it = arguments.item;
	it.save();
	it.fetch();
}
function callers(){ use( new models.User() ); }
}`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{InferArgsFiles: cfmlFilesIn(t, dir)}, dir, "svc/Svc.cfc"), map[string]string{
		"it.save":  "",
		"it.fetch": "method 'fetch' not found in User",
	})
}

// TestACallerChainedOnAGetterIsACallerOfTheMethod: Slatwall's controllers
// call their services as `getOrderService().addOrderItem( order = … )`. The
// call has no variable, so inference took it for a call of the caller's own
// addOrderItem and passed over it: with it the only caller, the argument
// stayed untyped. The chain is typed as an assignment of it would be.
func TestACallerChainedOnAGetterIsACallerOfTheMethod(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"models/Order.cfc": `component { function getTotal(){} }`,
		"svc/OrderService.cfc": `component {
function addOrderItem( required order ){ arguments.order.getTotal(); arguments.order.nope(); }
}`,
		"ctl/Cart.cfc": `component {
svc.OrderService function getOrderService(){ return new svc.OrderService(); }
function add(){ getOrderService().addOrderItem( order = new models.Order() ); }
}`,
	})

	got := reasonsWith(t, &Resolver{InferArgsFiles: cfmlFilesIn(t, dir)}, dir, "svc/OrderService.cfc")
	if got["arguments.order.getTotal"] != "" {
		t.Errorf("arguments.order.getTotal: %q, want it resolved", got["arguments.order.getTotal"])
	}

	if !strings.Contains(got["arguments.order.nope"], "method 'nope' not found in") {
		t.Errorf("arguments.order.nope: %q, want it checked against Order", got["arguments.order.nope"])
	}
}

// TestParseCallersRunsABoundedWayAhead: the workers may parse only a few
// files past what the loop has read. Their results were buffered for every
// candidate, so each inference held every caller's parse at once while the
// loop read them one at a time.
func TestParseCallersRunsABoundedWayAhead(t *testing.T) {
	dir := t.TempDir()
	files := make([]string, 0, 40)

	for i := range 40 {
		path := filepath.Join(dir, fmt.Sprintf("caller%02d.cfc", i))
		if err := os.WriteFile(path, []byte(`component { function f() { svc.run( 1 ); } }`), 0o600); err != nil {
			t.Fatal(err)
		}

		files = append(files, path)
	}

	r := &Resolver{FS: vfs.OS{}, Index: index.New(), InferArgsFiles: files}

	next, stop := r.parseCallers(files)
	defer stop()

	if _, ok := next(); !ok {
		t.Fatal("no parse handed over")
	}

	// Let the workers run as far ahead as they will.
	parsed := func() int {
		r.mu.RLock()
		defer r.mu.RUnlock()

		return len(r.handlerCache)
	}

	for last := -1; last != parsed(); {
		last = parsed()

		time.Sleep(50 * time.Millisecond)
	}

	// One read, prefetchWorkers buffered, and one more in each worker's hands.
	if got, limit := parsed(), 1+2*prefetchWorkers; got > limit {
		t.Errorf("after one file was read, %d of %d were parsed; want at most %d", got, len(files), limit)
	}
}

// A caller's loop variable, and an element read off a collection, are typed
// as they are for a call written in the caller (loopElement, elementOf), so an
// argument passed one of them is what the collection holds. Galaxie Blog's
// Bookings.toStruct( entity ) was passed both and reported 54 "no component ref".
func TestAnArgumentPassedALoopVariableOrAnElementIsTypedByItsCollection(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"models/Item.cfc": `component persistent="true" entityname="LoadedItem" { function loopM(){} function elemM(){} }`,
		"Svc.cfc": `component {
function viaLoop(){
	for ( var row in entityLoad("LoadedItem") ) {
		useLoop( row );
	}
}
function viaElement(){
	var found = entityLoad("LoadedItem");
	return useElement( found[ 1 ] );
}
function viaUntyped(){
	for ( var row in unknownList() ) {
		useUntyped( row );
	}
}
private function useLoop( required thing ){ arguments.thing.loopM(); arguments.thing.noLoop(); }
private function useElement( required thing ){ arguments.thing.elemM(); arguments.thing.noElem(); }
private function useUntyped( required thing ){ arguments.thing.untypedM(); }
}`,
	})

	got := reasonsWith(t, &Resolver{InferArgsFiles: cfmlFilesIn(t, dir)}, dir, "Svc.cfc")

	for _, k := range []string{"arguments.thing.loopM", "arguments.thing.elemM"} {
		if got[k] != "" {
			t.Errorf("%s: %q, want it resolved", k, got[k])
		}
	}

	for _, k := range []string{"arguments.thing.noLoop", "arguments.thing.noElem"} {
		if !strings.Contains(got[k], "not found in Item") {
			t.Errorf("%s: %q, want a method missing from Item", k, got[k])
		}
	}

	if !strings.Contains(got["arguments.thing.untypedM"], "no component ref") {
		t.Errorf("an untyped collection's element was typed: %q", got["arguments.thing.untypedM"])
	}
}

// duplicate( x ) is a copy of x: an instance of the same component. Lucee's
// duplicate tests (`var copy = duplicate( orig )`) were 76 "no component ref".
// A function written onto either one is a member the source does not declare
// and the copy carries, so such a pair is not typed; a copy of nothing typed
// is not either.
func TestADuplicateOfAComponentIsThatComponent(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Item.cfc": `component { function ready(){} }`,
		"Use.cfc": `component {
	function plain() {
		var orig = new Item();
		var copy = duplicate( orig );
		copy.ready();
		copy.missingCopy();
		var deep = duplicate( orig, true );
		deep.ready();
	}
	function mixin() {
		var orig = new Item();
		orig.injected = function() { return 1; };
		var copy = duplicate( orig );
		copy.injected();
	}
	function mixinOnCopy() {
		var orig = new Item();
		var copy = duplicate( orig );
		copy.added = function() { return 1; };
		copy.added();
	}
	function untyped() {
		var orig = makeSomething();
		var copy = duplicate( orig );
		copy.anything();
		var literal = duplicate( { a = 1 } );
		literal.anything2();
	}
}`,
	})

	got := reasonsWith(t, &Resolver{}, dir, "Use.cfc")

	if got["copy.ready"] != "" || got["deep.ready"] != "" {
		t.Errorf("a duplicate was not typed: copy.ready %q, deep.ready %q", got["copy.ready"], got["deep.ready"])
	}

	if !strings.Contains(got["copy.missingCopy"], "not found in Item") {
		t.Errorf("copy.missingCopy: %q, want a method missing from Item", got["copy.missingCopy"])
	}

	for _, k := range []string{"copy.injected", "copy.added"} {
		if got[k] != "" {
			t.Errorf("%s: %q, want a duplicate with a function written onto it accepted", k, got[k])
		}
	}

	for _, k := range []string{"copy.anything", "literal.anything2"} {
		if !strings.Contains(got[k], "no component ref") {
			t.Errorf("%s: %q, want an untyped duplicate", k, got[k])
		}
	}
}
