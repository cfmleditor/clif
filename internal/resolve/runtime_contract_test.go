package resolve

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
	cfpath "github.com/cfmleditor/clif/internal/path"
)

func TestWheelsRuntimeReceivers(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"wheels/databaseAdapters/Base.cfc":     "component {function quoteValue(){}}",
		"wheels/migrator/ColumnDefinition.cfc": "component {function toSQL(){}}",
		"wheels/Global.cfc":                    "component {function lockIt(){}}",
		"wheels/Model.cfc": `component {function run(){
 variables.wheels.class.adapter.quoteValue();
 variables.wheels.class.adapter.typo();
 }}`,
		"wheels/databaseAdapters/Abstract.cfc": `component {
 function addColumnToTable(required any column){ arguments.column.toSQL(); }
 function other(required any column){ arguments.column.arbitrary(); }
 }`,
		"Application.cfc": `component {
 function onApplicationStart(){ application.wo = application.wheelsdi.getInstance("global"); }
 function onSessionEnd(sessionScope,applicationScope){ arguments.applicationScope.wo.lockIt(); }
 }`,
	})

	for _, tc := range []struct{ file, key string }{
		{"wheels/Model.cfc", "variables.wheels.class.adapter.quoteValue"},
		{"wheels/databaseAdapters/Abstract.cfc", "arguments.column.toSQL"},
		{"Application.cfc", "arguments.applicationScope.wo.lockIt"},
	} {
		reasons := reasonsWith(t, &Resolver{}, dir, tc.file)
		expectReasons(t, reasons, map[string]string{tc.key: ""})

		if tc.file == "wheels/Model.cfc" && !strings.Contains(reasons["variables.wheels.class.adapter.typo"], "no component ref") {
			t.Fatal(reasons)
		}

		if tc.file == "wheels/databaseAdapters/Abstract.cfc" && !strings.Contains(reasons["arguments.column.arbitrary"], "no component ref") {
			t.Fatal(reasons)
		}
	}
}

func TestOptionalInjectedDefault(t *testing.T) {
	dir := t.TempDir()
	src := `component {
 function init(any injected=""){
 variables.cache = isObject(arguments.injected)
 ? arguments.injected : new shared.Cache();
 }
 function run(){
 variables.cache.readIndex();
 }
 }`
	writeFiles(t, dir, map[string]string{"Client.cfc": src, "shared/Cache.cfc": "component {function readIndex(){}}"})

	r := &Resolver{}
	reasons := reasonsWith(t, r, dir, "Client.cfc")

	reason := reasons["variables.cache.readIndex"]
	if !strings.Contains(reason, "no component ref") {
		t.Fatal(reasons)
	}

	for _, tc := range []struct {
		from, to, method string
		strict, want     bool
	}{
		{"", "", "readIndex", false, true},
		{"", "", "typo", false, false},
		{"", "", "readIndex", true, false},
		{"? arguments.injected", "? arguments.other", "readIndex", false, false},
		{"any injected=\"\"", "required any injected", "readIndex", false, false},
		{"function run(){", "function run(){ variables.cache = unknown();", "readIndex", false, false},
	} {
		pr := parser.Parse(cfpath.ToURI(filepath.Join(dir, "Client.cfc")), strings.Replace(src, tc.from, tc.to, 1))
		c := &parser.CallSite{Variable: "variables.cache", FuncName: tc.method, Caller: "run"}

		_, _, rule := r.ClassifyReasonRule(c, reason, ClassifyOptions{KeepUntypedHops: tc.strict}, pr, dir)
		if (rule == "injectedDefault") != tc.want {
			t.Errorf("%+v got %s assignments %+v", tc, rule, pr.Assignments())
		}
	}
}
