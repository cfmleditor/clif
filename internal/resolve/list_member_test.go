package resolve

import (
	"strings"
	"testing"
)

func TestRequestListMemberChain(t *testing.T) {
	const page = `component {
 function run(rc) {
 rc.ids.listToArray().map(function(id){return id;});
 rc.ids.listToArray().notAnArrayMethod();
 rc.ids.other().map(function(id){return id;});
 }
 }`

	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"Handler.cfc": page})

	got := reasonsIn(t, dir, "Handler.cfc")
	if reason, ok := got["rc.ids.listToArray.map"]; !ok || reason != "" || !strings.Contains(got["rc.ids.listToArray.notAnArrayMethod"], "native.array") || got["rc.ids.other.map"] == "" {
		t.Errorf("chain: %v", got)
	}

	dir = t.TempDir()
	writeFiles(t, dir, map[string]string{"Handler.cfc": page, "Other.cfc": "component {function listToArray(){}}"})

	if got := reasonsIn(t, dir, "Handler.cfc"); got["rc.ids.listToArray.map"] == "" {
		t.Errorf("ambiguous: %v", got)
	}
}
