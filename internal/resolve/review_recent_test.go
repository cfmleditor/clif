package resolve

import (
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
)

// Writing a value back into the map it was read from ends, whatever it types.
func TestReviewStructMapWriteBackEnds(t *testing.T) {
	for name, src := range map[string]string{
		"field": `component {
	function touch(id) {
		var u = variables.users[id];
		u.save();
		variables.users[id] = u;
	}
}`,
		"local": `component {
	function touch(id) {
		var users = {};
		var u = users[id];
		u.save();
		users[id] = u;
		return users;
	}
	function use() {
		var all = touch(1);
		for ( var k in all ) { all[k].save(); }
	}
}`,
		"callback": `component {
	variables.users = {};
	function touch() {
		variables.users.each(function(k, u) {
			u.save();
			variables.users[k] = u;
		});
	}
}`,
		"two maps": `component {
	function touch(id) {
		var a = variables.one[id];
		var b = variables.two[id];
		variables.one[id] = b;
		variables.two[id] = a;
		a.save();
		b.save();
	}
}`,
	} {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{"Cache.cfc": src})

		if got := reasonsWith(t, &Resolver{}, dir, "Cache.cfc"); got == nil {
			t.Errorf("%s: no answer", name)
		}
	}
}

func TestReviewDerivedSuperReturnIsNotTheParents(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Owner.cfc":   `component { function rename() {} }`,
		"Account.cfc": `component { Owner function getOwner() { return new Owner(); } }`,
		"Base.cfc":    `component { Account function load() { return new Account(); } }`,
		"Child.cfc":   `component extends="Base" { function load() { return super.load().getOwner(); } }`,
		"Page.cfc":    `component { function run() { var c = new Child(); var x = c.load(); x.rename(); } }`,
	})

	expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Page.cfc"), map[string]string{"x.rename": ""})
}

func TestReviewQueryTagAttributesBeforeName(t *testing.T) {
	// The control: a plain query is typed, so an array method on it is reported.
	control := t.TempDir()
	writeFiles(t, control, map[string]string{"Page.cfc": "<cfcomponent><cffunction name=\"run\">\n<cfquery name=\"q\">\nselect 1\n</cfquery>\n<cfset q.keyList()>\n</cffunction></cfcomponent>"})

	if got := reasonsWith(t, &Resolver{}, control, "Page.cfc"); got["q.keyList"] == "" {
		t.Fatalf("a plain query is not typed: %v", got)
	}

	for _, tag := range []string{`dbtype="hql" name="q"`, `returntype="array" name="q"`} {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"Page.cfc": "<cfcomponent><cffunction name=\"run\">\n<cfquery " + tag + ">\nselect 1\n</cfquery>\n<cfset q.keyList()>\n</cffunction></cfcomponent>",
		})

		if got := reasonsWith(t, &Resolver{}, dir, "Page.cfc")["q.keyList"]; strings.Contains(got, "native.query") {
			t.Errorf("%s: %s", tag, got)
		}
	}
}

func TestReviewStructNamedHopWithAMissingBaseStaysDynamic(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Child.cfc": `component extends="missing.Base" { function run(data) { this.update(data).getErrors(); } }`,
		"Plain.cfc": `component { function run(data) { this.update(data).getErrors(); } }`,
	})

	got := reasonsWith(t, &Resolver{}, dir, "Child.cfc")
	if reason := got["update.getErrors"]; strings.Contains(reason, "struct") {
		t.Errorf("checked against a struct with the base missing: %s", reason)
	}
}

func TestReviewUntypedInjectionWithNothingAboveIsStillChecked(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Base.cfc":  `component { function init(svc) { variables.svc = arguments.svc; return this; } }`,
		"Child.cfc": `component extends="Base" { function f() { variables.svc.typo(); } }`,
	})

	got := reasonsWith(t, &Resolver{}, dir, "Child.cfc")
	if got["variables.svc.typo"] == "" {
		t.Errorf("accepted as dynamic: %v", got)
	}
}

func TestReviewUniqueORMQueryIsNotACollection(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"Account.cfc": `component persistent="true" {}`})

	r := &Resolver{}
	reasonsWith(t, r, dir, "Account.cfc")

	for call, unique := range map[string]bool{
		`ormExecuteQuery("from Account")`:                            false,
		`ormExecuteQuery("from Account where id=:id", {id=1}, true)`: true,
		`ormExecuteQuery("from Account", true)`:                      true,
		`ormExecuteQuery("from Account", {id=1}, unique=true)`:       true,
	} {
		got := r.ormQueryFieldEntity(allTokens(call), nil, dir)
		if (got == "") != unique {
			t.Errorf("%s: element %q, unique=%v", call, got, unique)
		}
	}
}

func TestReviewQueryTextAssignedTwiceIsNotOneLiteral(t *testing.T) {
	once := [][]parser.Token{allTokens(`var q = "from Account"`)}
	if got := localStringLiteral(once, "q"); got != `"from Account"` {
		t.Errorf("once: %q", got)
	}

	for _, again := range []string{`q = "from Archived"`, `if (old) { q = "from Archived"`, `q &= " join x"`} {
		if got := localStringLiteral(append(once, allTokens(again)), "q"); got != "" {
			t.Errorf("after %s: %q", again, got)
		}
	}
}

func TestReviewSuperReturnReadsTheWholeBody(t *testing.T) {
	for src, want := range map[string]bool{
		`return super.get();`:                                             true,
		`if (c) return super.get(); return "";`:                           false,
		`if (c) return super.get(); return x`:                             false,
		`var f = function() { return 1; }; return super.get();`:           true,
		`var f = (x) => { return x; }; return super.get();`:               true,
		`var o = x.return; return super.get();`:                           true,
		`var f = function(a) { return a; }; var y = 1; return this.get()`: false,
	} {
		if got := bodyReturnsSuperSameMethod(allTokens(src), "get"); got != want {
			t.Errorf("%s: %v", src, got)
		}
	}
}

func TestReviewReturnedMapNameSkipsNestedReturns(t *testing.T) {
	for _, src := range []string{
		`variables.all.each((k) => { return k; }); return variables.all;`,
		`var x = obj.return; return variables.all;`,
	} {
		if name, field := returnedSimpleMapName(allTokens(src)); name != "all" || !field {
			t.Errorf("%s: %q %v", src, name, field)
		}
	}
}
