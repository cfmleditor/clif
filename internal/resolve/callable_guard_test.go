package resolve

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCallableGuard(t *testing.T) {
	dir := t.TempDir()

	const src = `<cfscript>
a=(isCustomFunction(menu.label)? menu.label():0);
b=(isCustomFunction(menu.other)? menu.bad():0);
c=(!isCustomFunction(menu.neg)? menu.neg():0);
d=(flag||isCustomFunction(menu.orGuard)? menu.orGuard():0);
e=(isCustomFunction(menu.other)? 1:menu.other());
if(isCustomFunction(menu.href)||isClosure(menu.href)){attrs["link"]=menu.href();}
if(isCustomFunction(menu.no)||isClosure(menu.yes)){attrs["link"]=menu.no();}
if(isCustomFunction(menu.old)){menu.old=0; menu.old();}
</cfscript>`
	if err := os.WriteFile(filepath.Join(dir, "test.cfm"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	got := reasonsIn(t, dir, "test.cfm")
	for _, name := range []string{"label", "bad", "neg", "orGuard", "other", "href", "no", "old"} {
		reason, ok := got["menu."+name]
		if !ok || (reason == "") != (name == "label" || name == "href") {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
