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
