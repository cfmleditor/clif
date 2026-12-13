package resolve

import (
	"strings"
	"testing"
)

func TestSpecBodyContinuation(t *testing.T) {
	const spec = `component extends="testbox.system.BaseSpec"{
 function run(){
 aroundEach(function(spec,suite){
 arguments.spec.body();
 arguments.spec.typo();
 });
 }
 }`

	for _, tc := range []struct {
		from, to string
		ok       bool
	}{
		{"", "", true},
		{"testbox.system.BaseSpec", "Other", false},
		{"aroundEach", "beforeEach", false},
		{"spec,suite", "suite,spec", false},
		{"arguments.spec.body", "arguments.spec=other; arguments.spec.body", false},
		{"function run", "function aroundEach(body){} function run", false},
	} {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{"Spec.cfc": strings.Replace(spec, tc.from, tc.to, 1), "testbox/system/BaseSpec.cfc": "component {}"})

		got := reasonsIn(t, dir, "Spec.cfc")
		if reason, ok := got["arguments.spec.body"]; !ok || (reason == "") != tc.ok || got["arguments.spec.typo"] == "" {
			t.Errorf("%+v: %v", tc, got)
		}
	}
}

func TestSpecRunnerTargets(t *testing.T) {
	for _, prefix := range []string{"testbox/system/", "wheels/wheelstest/system/"} {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			prefix + "BaseSpec.cfc": `component {
 function runSpec(runner){
 arguments.runner.getTestBox().announceToModules();
 arguments.runner.getTestBox().unknownMethod();
 }
 }`,
			prefix + "runners/BDDRunner.cfc": `component {
 function init(testBox){ variables.testbox=arguments.testbox; }
 function testSuite(target){
 thread.target=arguments.target;
 thread.target.runSpec(runner=this);
 thread.target.misspelled();
 }
 }`,
			prefix + "TestBox.cfc": "component {function announceToModules(){}}",
		})

		got := reasonsIn(t, dir, prefix+"BaseSpec.cfc")
		if s, ok := got["arguments.runner.getTestBox.announceToModules"]; !ok || s != "" || got["arguments.runner.getTestBox.unknownMethod"] == "" {
			t.Error(got)
		}

		got = reasonsIn(t, dir, prefix+"runners/BDDRunner.cfc")
		if s, ok := got["thread.target.runSpec"]; !ok || s != "" || got["thread.target.misspelled"] == "" {
			t.Error(got)
		}
	}
}

func TestSuiteLifecycleCallbacks(t *testing.T) {
	const src = `component {
 function beforeEach(body){this.$suitesReverseLookup[this.$suiteContext].beforeEach=arguments.body;}
 function afterEach(body){this.$suitesReverseLookup[this.$suiteContext].afterEach=arguments.body;}
 function runBeforeEachClosures(required suite,required spec){
 arguments.suite.beforeEach(currentSpec=arguments.spec.name,data=arguments.suite.beforeEachData);
 }
 function runAfterEachClosures(required suite,required spec){
 arguments.suite.afterEach(currentSpec=arguments.spec.name,data=arguments.suite.afterEachData);
 var parentSuite=arguments.suite.parentRef;
 while(!isSimpleValue(parentSuite)){
 parentSuite.afterEach(currentSpec=arguments.spec.name,data=parentSuite.afterEachData);
 parentSuite=parentSuite.parentRef;
 }
 }
 }`

	for _, tc := range []struct {
		prefix, from, to      string
		before, after, parent bool
	}{
		{"testbox/system/", "", "", true, true, true},
		{"wheels/wheelstest/system/", "", "", true, true, true},
		{"other/system/", "", "", false, false, false},
		{"testbox/system/", "beforeEach=arguments.body", "beforeEach=other", false, true, true},
		{"testbox/system/", "var parentSuite=arguments.suite.parentRef", "var parentSuite=other", true, true, false},
		{"testbox/system/", "parentSuite.afterEach(", "parentSuite=other; parentSuite.afterEach(", true, true, false},
		{"testbox/system/", "arguments.suite.beforeEach(", "arguments.suite=other; arguments.suite.beforeEach(", false, true, true},
	} {
		dir := t.TempDir()
		path := tc.prefix + "BaseSpec.cfc"
		writeFiles(t, dir, map[string]string{path: strings.Replace(src, tc.from, tc.to, 1)})

		got := reasonsIn(t, dir, path)
		for key, want := range map[string]bool{"arguments.suite.beforeEach": tc.before, "arguments.suite.afterEach": tc.after, "parentSuite.afterEach": tc.parent} {
			if why, ok := got[key]; !ok || (why == "") != want {
				t.Errorf("%+v %s: %v", tc, key, got)
			}
		}
	}
}

func TestAroundEachBareSpec(t *testing.T) {
	for _, tc := range []struct {
		prefix, action string
		want           bool
	}{
		{"", "", true},
		{"data={myData:x},body=", "", true},
		{"data=", "", false},
		{"", "var spec=other;", false},
		{"", "spec.body=other;", false},
	} {
		dir := t.TempDir()
		src := `component extends="testbox.system.BaseSpec"{
 function run(){
 aroundEach(` + tc.prefix + `function(spec,suite){
 ` + tc.action + `
 spec.body();
 });
 }
 }`
		writeFiles(t, dir, map[string]string{"Spec.cfc": src, "testbox/system/BaseSpec.cfc": "component {}"})

		if why, ok := reasonsIn(t, dir, "Spec.cfc")["spec.body"]; !ok || (why == "") != tc.want {
			t.Errorf("%+v: %s", tc, why)
		}
	}
}

func TestSuiteCallbackTree(t *testing.T) {
	const (
		src = `component {
 function beforeEach(body){this.$suitesReverseLookup[this.$suiteContext].beforeEach=arguments.body;}
 function runBeforeEachClosures(required suite,required spec){
 var reverseTree=[];
 var parentSuite=arguments.suite.parentRef;
 while(!isSimpleValue(parentSuite)){
 arrayAppend(reverseTree,{beforeEach:parentSuite.beforeEach,beforeEachData:parentSuite.beforeEachData});
 parentSuite=parentSuite.parentRef;
 }
 arrayEach(getUtility().getAnnotatedMethods(annotation="beforeEach",metadata=getMetadata(this)),function(item){
 arrayAppend(reverseTree,{beforeEach:this[arguments.item.name],beforeEachData:{}});
 });
 arraySort(reverseTree,function(a,b){return -1;});
 arrayEach(reverseTree,function(item){
 item.beforeEach(currentSpec=spec.name,data=item.beforeEachData);
 });
 }
 }`
		file = "wheels/wheelstest/system/BaseSpec.cfc"
	)

	for _, tc := range []struct {
		from, to string
		want     bool
	}{
		{"", "", true},
		{"arraySort(", "arrayAppend(reverseTree,other); arraySort(", false},
		{"beforeEach:parentSuite.beforeEach", "beforeEach:other", false},
		{"item.beforeEach(", "item=other; item.beforeEach(", false},
		{"arrayEach(reverseTree", "arrayEach(other", false},
	} {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{file: strings.Replace(src, tc.from, tc.to, 1)})

		if why, ok := reasonsIn(t, dir, file)["item.beforeEach"]; !ok || (why == "") != tc.want {
			t.Errorf("%+v: %s", tc, why)
		}
	}
}
