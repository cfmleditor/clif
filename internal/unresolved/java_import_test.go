package unresolved

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
	"github.com/cfmleditor/clif/internal/vfs"
)

func TestJavaImportEvidence(t *testing.T) {
	for _, tc := range []struct{ src, target string }{
		{"import org.apache.poi.Version; var x=Version::getVersion();", "org.apache.poi.Version"},
		{"import 'org.apache.poi.Version'; var x=Version::getVersion();", "org.apache.poi.Version"},
		{"import java.util.*; var map=new LinkedHashMap(); map.size();", ""},
		{"import other.System; var x=System::setProperty('a','b');", ""},
		{"import other.Version; import org.apache.poi.Version; var x=Version::getVersion();", ""},
		{"/* import org.apache.poi.Version; */var x=Version::getVersion();", ""},
		{"if(true){import org.apache.poi.Version;} var x=Version::getVersion();", ""},
		{"import org.apache.poi.Version; var x=Version::getVersions();", ""},
		{"import org.apache.poi.Version; var v=new Version(); v.getVersion();", ""},
		{"import java.util.*; var x=LinkedHashMap::size();", ""},
		// HashMap has a bundled stub that declares size, so that call resolves; an
		// undeclared method on it is a finding with no Java evidence.
		{"import java.util.*; var map=new HashMap(); map.frobnicate();", ""},
		// Any Java object's getClass() names its class; Lucee's tests do this
		// in an inline component's own import scope.
		{"var c = new component { import com.x.Categories; function n(){ return new Categories().getClass().getName(); } };", "com.x.Categories"},
		{"import com.x.*; var n=new Categories().getClass().getSimpleName();", "com.x.Categories"},
		{"var n=new Categories().getClass().getName();", ""},
		{"import com.x.Categories; var n=new Categories().getClass().getFields();", ""},
		{"var c = new component { import com.x.Categories; }; var n=new Categories().getClass().getName();", ""},
		{"import com.x.Categories; var n=new Categories(new Other()).getClass().getName();", ""},
	} {
		t.Run(tc.src, func(t *testing.T) {
			dir := t.TempDir()

			p := filepath.Join(dir, "Demo.cfc")
			if err := os.WriteFile(p, []byte("component { function run(){"+tc.src+"} }"), 0o600); err != nil {
				t.Fatal(err)
			}

			files := []string{p}

			r := Scan(vfs.OS{}, files, files, &Options{Confidence: true, WorkspaceFolders: []string{dir}})
			if len(r.Calls) != 1 {
				t.Fatalf("calls: %+v", r.Calls)
			}

			i := r.Calls[0].Inference
			if tc.target == "" && i != nil || tc.target != "" && (i == nil || i.Target != tc.target) {
				t.Fatalf("got %+v, want %q", i, tc.target)
			}
		})
	}
}

// A bare name no component answers is the Java class the enclosing imports,
// or java.lang, name, when clif bundles a stub of it: checked against the
// stub, so a method it lacks is still reported. A class with no stub, an
// import in a block that has closed, and one an explicit import names
// elsewhere stay findings (TestJavaImportEvidence).
func TestAJavaClassWithAStubIsCheckedAgainstIt(t *testing.T) {
	for _, tc := range []struct {
		src      string
		resolved bool
	}{
		{"var x=System::setProperty('a','b');", true},
		{"var x=System::setPropertie('a','b');", false},
		{"import java.util.*; var x=Double::valueOf('1');", true},
		{"import other.System; var x=System::setProperty('a','b');", false},
		{"var c = new component { import java.io.FileOutputStream; function n(){ var o = new FileOutputStream('x'); o.flush(); } };", true},
		{"var c = new component { import java.io.FileOutputStream; function n(){ var o = new FileOutputStream('x'); o.flushes(); } };", false},
		{"var c = new component { import java.io.FileOutputStream; }; var o = new FileOutputStream('x'); o.flush();", false},
		{"if(true){import java.io.FileOutputStream;} var o = new FileOutputStream('x'); o.flush();", false},
		{"import org.apache.poi.Version; var x=Version::getVersion();", false},
	} {
		t.Run(tc.src, func(t *testing.T) {
			dir := t.TempDir()

			p := filepath.Join(dir, "Demo.cfc")
			if err := os.WriteFile(p, []byte("component { function run(){"+tc.src+"} }"), 0o600); err != nil {
				t.Fatal(err)
			}

			files := []string{p}

			r := Scan(vfs.OS{}, files, files, &Options{WorkspaceFolders: []string{dir}})
			if tc.resolved != (len(r.Calls) == 0) {
				t.Fatalf("calls: %+v, want resolved %v", r.Calls, tc.resolved)
			}
		})
	}
}

func TestReflectionChainEvidence(t *testing.T) {
	const src = `component {function run(item){item.getName();var obj=item.getConstructor([1]).newInstance([2]);}}`

	pr := parser.ParseWithOptions("file:///demo.cfc", src, &parser.ParseOptions{ExtractCalls: true})

	a := annotator{calls: pr.AllCalls()}
	for i := range a.calls {
		site := &a.calls[i]
		if site.FuncName != "newInstance" {
			continue
		}

		got := a.javaChain(site)
		if got == nil || got.Target != "java.lang.reflect.Constructor" {
			t.Fatal(got)
		}

		site.Variable = "other"
		if a.javaChain(site) != nil {
			t.Fatal("different receiver")
		}

		return
	}

	t.Fatal("missing constructor chain")
}
