package resolve

import "testing"

// A bare call the code checks the component has before making it is not a
// missing function: Wheels runs a subclass's optional config() behind
// `StructKeyExists(variables, "config")`, and a runner a spec's setup() behind
// `StructKeyExists(this, "setup")`. A check of another name, a check of a
// struct that is not the component's own scope, and a call outside the
// checked block are still reported.
func TestABareCallBehindAnExistenceCheckIsDynamic(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Base.cfc": `component {}`,
		"Host.cfc": `component extends="Base" {
	function run() {
		if (StructKeyExists(variables, "config")) {
			config();
		}
		if (StructKeyExists(this, "setup")) {
			setup();
		}
		if (StructKeyExists(variables, "other")) {
			teardown();
		}
		if (StructKeyExists(local, "prepare")) {
			prepare();
		}
		if (!StructKeyExists(this, "early")) {
			return;
		}
		early();
		later();
	}
}`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Host.cfc"), map[string]string{
		"config": "", "setup": "", "early": "",
		"teardown": "not found in extends chain", "prepare": "not found in extends chain", "later": "not found in extends chain",
	})
}

// A bare call through a closure's parameter is a call through the value
// passed: `(env, fn) => { fn(); }` inside describe()'s own closure, as a spec
// writes it. A name no closure holding the call declares is still reported,
// though a sibling closure declares it.
func TestABareCallThroughAnEnclosingClosuresParameterIsDynamic(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Base.cfc": `component {}`,
		"Spec.cfc": `component extends="Base" {
	function run() {
		describe("x", () => {
			var withEnv = (env, fn) => {
				try {
					fn();
				} finally {
					gone();
				}
			};
			var outer = (cb) => {
				var inner = () => { cb(); };
			};
			var sibling = (gone) => { return gone; };
		});
	}
}`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Spec.cfc"), map[string]string{
		"fn": "", "cb": "", "gone": "not found in extends chain",
	})
}
