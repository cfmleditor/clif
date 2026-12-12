package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/frameworkapi"
)

func TestGeneratedStubFollowsArgumentComponent(t *testing.T) {
	root, out := t.TempDir(), t.TempDir()

	event := filepath.Join(root, "LogEvent.cfc")
	if err := os.WriteFile(event, []byte(`component { function getMessage() {} }`), 0o600); err != nil {
		t.Fatal(err)
	}

	appender := filepath.Join(root, "Appender.cfc")
	if err := os.WriteFile(appender, []byte(`component { function logMessage(required test.LogEvent event) {} }`), 0o600); err != nil {
		t.Fatal(err)
	}

	g := &generator{src: &frameworkapi.Source{Prefix: "test"}, root: root, out: out}
	if err := g.emit(appender); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(filepath.Join(out, "Appender.cfc"))
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Contains(g.todo, event) || !strings.Contains(string(data), "required test.LogEvent event") {
		t.Fatalf("argument component was not queued and qualified: todo=%v stub=%s", g.todo, data)
	}
}

func TestGeneratedStubPreservesInterface(t *testing.T) {
	for _, source := range []string{
		`interface { function getName(); }`,
		`<cfinterface><cffunction name="getName"></cffunction></cfinterface>`,
	} {
		t.Run(source, func(t *testing.T) {
			root, out := t.TempDir(), t.TempDir()

			path := filepath.Join(root, "ICache.cfc")
			if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
				t.Fatal(err)
			}

			g := &generator{src: &frameworkapi.Source{Prefix: "test"}, root: root, out: out}
			if err := g.emit(path); err != nil {
				t.Fatal(err)
			}

			data, err := os.ReadFile(filepath.Join(out, "ICache.cfc"))
			if err != nil {
				t.Fatal(err)
			}

			if !declaresInterface(string(data)) || !strings.Contains(string(data), "function getName();") {
				t.Fatalf("stub lost interface declaration or method: %s", data)
			}
		})
	}
}

func TestArtifactPathReturnInference(t *testing.T) {
	root := t.TempDir()

	files := map[string]string{
		"ConfigService.cfc": `component { function getSetting() { return ""; } }`,
		"ArtifactService.cfc": `component {
	property name="configService" inject="ConfigService";
	function getPackagePath(required packageName) {
		var path = getArtifactsDirectory() & arguments.packageName;
		return path;
	}
	string function getArtifactsDirectory() {
		var path = configService.getSetting("artifactsDirectory");
		return path;
	}
}`,
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	g := &generator{src: &frameworkapi.Source{Prefix: "commandbox"}, root: root}

	src, err := g.load(filepath.Join(root, "ArtifactService.cfc"))
	if err != nil {
		t.Fatal(err)
	}

	found := false

	for i := range src.pr.Funcs {
		if f := &src.pr.Funcs[i]; f.Name == "getPackagePath" {
			found = true

			if got := g.returnType(src, f); got != "" {
				t.Errorf("getPackagePath return type = %q, want no component type", got)
			}
		}
	}

	if !found {
		t.Fatal("getPackagePath not parsed")
	}

	if got := g.funcLookup(root)("ArtifactService", "getArtifactsDirectory"); got != "" {
		t.Errorf("string method lookup = %q, want no component type", got)
	}
}

// TestAStubReturnsAnotherFrameworksDocumentedClass: cborm documents
// getObjectPopulator() as a coldbox.system class its own source does not hold
// but ColdBox's stubs, generated earlier in the run, do; and its deprecated
// getBeanPopulator() is `return getObjectPopulator();`. Both stubs carry the
// type. A documented class no earlier stub holds is still left out.
func TestAStubReturnsAnotherFrameworksDocumentedClass(t *testing.T) {
	root, stubs := t.TempDir(), t.TempDir()

	populator := filepath.Join(stubs, "coldbox", "coldbox", "system", "core", "dynamic", "ObjectPopulator.cfc")
	if err := os.MkdirAll(filepath.Dir(populator), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(populator, []byte(`component { function populateFromStruct() {} }`), 0o600); err != nil {
		t.Fatal(err)
	}

	service := filepath.Join(root, "BaseORMService.cfc")
	source := `component {
	/**
	 * @deprecated Use getObjectPopulator()
	 */
	function getBeanPopulator(){
		return getObjectPopulator();
	}

	/**
	 * Get the populator
	 *
	 * @return coldbox.system.core.dynamic.ObjectPopulator
	 */
	function getObjectPopulator(){
		return variables.populator;
	}

	/**
	 * @return coldbox.system.core.dynamic.Missing
	 */
	function getMissing(){
		return variables.missing;
	}
}`

	if err := os.WriteFile(service, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(stubs, "cborm", "cborm", "models")
	g := &generator{src: &frameworkapi.Source{Framework: "cborm", Prefix: "cborm"}, root: root, out: out, stubs: stubs}

	if err := g.emit(service); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(filepath.Join(out, "BaseORMService.cfc"))
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		"coldbox.system.core.dynamic.ObjectPopulator function getBeanPopulator()",
		"coldbox.system.core.dynamic.ObjectPopulator function getObjectPopulator()",
		"\tfunction getMissing()",
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("stub lacks %q:\n%s", want, data)
		}
	}
}

func TestExplicitInterfaceContractPrecedesFactoryBranchInference(t *testing.T) {
	root, out := t.TempDir(), t.TempDir()
	for name, source := range map[string]string{
		"IValue.cfc":   `interface {string function shared();}`,
		"Concrete.cfc": `component implements="IValue" {string function shared(){} function engineOnly(){}}`,
		"Factory.cfc":  "component {\n/**\n * @return IValue\n */\n function create(){return new Concrete();}\n}",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	g := &generator{src: &frameworkapi.Source{Prefix: "test", Extra: []string{"test.IValue"}}, root: root, out: out}
	if err := g.emit(filepath.Join(root, "Factory.cfc")); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(filepath.Join(out, "Factory.cfc"))
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(data), "test.IValue function create") {
		t.Fatalf("factory branch displaced explicit interface: %s", data)
	}
}

func TestBoxLangProcessorSignatures(t *testing.T) {
	root, out := t.TempDir(), t.TempDir()
	src := &frameworkapi.Source{Framework: "bxai", Prefix: "bxModules.bxai", Extra: []string{"bxModules.bxai.Processor"}}

	err := os.WriteFile(filepath.Join(root, "Processor.bx"), []byte(`class {
 static struct function process(required string name) {}
 private static any function hidden() {}
 function instance() {}
 }`), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	if err := generate(src, root, out); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(filepath.Join(out, "bxai", "bxModules", "bxai", "Processor.cfc"))
	if err != nil {
		t.Fatal(err)
	}

	s := string(data)
	if !strings.Contains(s, "static struct function process( required string name )") || strings.Contains(s, "hidden") || strings.Contains(s, "instance") {
		t.Fatal(s)
	}
}
