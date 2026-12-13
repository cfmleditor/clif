package unresolved

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

func TestReceiverEvidence(t *testing.T) {
	const owner = `component {
 this.actions={ mappers={"theName": function(){return this.getName();}} };
 this.callbacks={ mappers={'theName': () => variables.getName()} };
 function getName(){} function getSlug(){}
 private function secret(){}
}`

	for _, tc := range []struct{ name, body, extra, policy string }{
		{"reflection", "item.getClass().getName();", "", "java-reflection"},
		{"carriage returns", "\ritem.getClass().getName();\r", "", "java-reflection"},
		{"not reflection", "item.getClass(1).getName();", "", ""},
		{"bcrypt", `variables.opts.bCrypt=createObject("java","BCrypt").init();var settings=variables.opts;settings.bCrypt.checkpw(y,z);`, "", "bcrypt-api"},
		{"isolated", "settings.bCrypt.checkpw(y,z);", "", ""},
		{"getter", "item.getSite().getSlug();", "", "getter-source"},
		{"getter and other", "item.getSite().getSlug();", "component{function getSlug(){}}", "getter-source"},
		{"wrong name", "item.getOther().getSlug();", "", ""},
		{"private", "item.getSite().secret();", "", ""},
		{"reassigned", "item=x;item=y;item.getSite().getSlug();", "", ""},
		{"argument", "item.getSite(1).getSlug();", "", ""},
		{"nested function", "p=new Site();p.actions.mappers.theName();", "", "nested-callback"},
		{"nested lambda", "p=entityNew('Site');p.callbacks.mappers.theName();", "", "nested-callback"},
		{"wrong property", "p=new Site();p.actions.other.theName();", "", ""},
		{"wrong callback", "p=new Site();p.actions.mappers.typo();", "", ""},
		{"overwritten", "p=new Site();p.actions={};p.actions.mappers.theName();", "", ""},
		{"different constructors", "p=new Site();p=new Other();p.actions.mappers.theName();", "component{}", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			page := filepath.Join(dir, "demo.cfm")
			site := filepath.Join(dir, "Site.cfc")

			var files []string

			for path, src := range map[string]string{page: "<cfscript>" + tc.body + "</cfscript>", site: owner, filepath.Join(dir, "Other.cfc"): tc.extra} {
				if src == "" {
					continue
				}

				if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
					t.Fatal(err)
				}

				files = append(files, path)
			}

			r := Scan(vfs.OS{}, files, []string{page}, &Options{Confidence: true, WorkspaceFolders: []string{dir}})
			if r.Err != nil || len(r.Calls) == 0 {
				t.Fatalf("unexpected report %+v", r)
			}

			got := ""

			for i := range r.Calls {
				if inf := r.Calls[i].Inference; inf != nil {
					if inf.Target != site && inf.Target != "java.lang.Class" && inf.Target != "BCrypt" {
						t.Fatalf("target %+v", inf)
					}

					got = inf.Policy
				}
			}

			if got != tc.policy {
				t.Fatalf("want %q got %q: %+v", tc.policy, got, r.Calls)
			}
		})
	}
}

func TestGetterApplicationBoundary(t *testing.T) {
	dir := t.TempDir()
	page := filepath.Join(dir, "app", "views", "demo.cfm")
	local := filepath.Join(dir, "app", "model", "Site.cfc")
	remote := filepath.Join(dir, "other", "Site.cfc")

	const model = "component{function getSlug(){}}"

	var files []string

	for path, src := range map[string]string{page: "<cfscript>item.getSite().getSlug();</cfscript>", local: model, remote: model, filepath.Join(dir, "app", "Application.cfc"): "component{}", filepath.Join(dir, "other", "Application.cfc"): "component{}"} {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}

		files = append(files, path)
	}

	r := Scan(vfs.OS{}, files, []string{page}, &Options{Confidence: true, WorkspaceFolders: []string{dir}})
	for i := range r.Calls {
		if inf := r.Calls[i].Inference; inf != nil && inf.Target == local {
			return
		}
	}

	t.Fatalf("missing local getter match %+v", r.Calls)
}

func TestClosureLocalReceiverWrites(t *testing.T) {
	for _, tc := range []struct {
		name, other string
		want        bool
	}{
		{"sibling local", "var item=duplicate(other);", true},
		{"captured write", "item=duplicate(other);", false},
		{"same scope", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, "Callbacks.cfc")

			body := "var item=duplicate(input);"
			if tc.other == "" {
				body += "item=duplicate(other);"
			}

			src := "component {function run(){it(function(spec){" + tc.other + "});it(function(spec){" + body + "expect(item.getClass().getName());});} function getName(){}}"
			if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
				t.Fatal(err)
			}

			rep := Scan(vfs.OS{}, []string{file}, nil, &Options{Confidence: true, WorkspaceFolders: []string{dir}})
			for i := range rep.Calls {
				c := &rep.Calls[i]
				if c.Function == "getName" {
					if (c.Inference != nil && c.Inference.Policy == "java-reflection") != tc.want {
						t.Fatalf("inference %+v", c.Inference)
					}

					return
				}
			}

			t.Fatalf("missing getName: %+v", rep)
		})
	}
}

func TestSiblingLocalsCannotPoolMethods(t *testing.T) {
	dir := t.TempDir()

	var files []string

	for name, src := range map[string]string{
		"Use.cfc": `component {function run(){
 it(()=>{var spec=new Holder();spec.client.visitUrl();});
 it(()=>{var spec=new Holder();spec.client.assertSee();});
 }}`,
		"Holder.cfc": "component {}",
		"Client.cfc": "component {function visitUrl(){} function assertSee(){}}",
	} {
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}

		files = append(files, file)
	}

	rep := Scan(vfs.OS{}, files, []string{filepath.Join(dir, "Use.cfc")}, &Options{Confidence: true, WorkspaceFolders: []string{dir}})
	seen := 0

	for i := range rep.Calls {
		c := &rep.Calls[i]
		if c.Function == "visitUrl" || c.Function == "assertSee" {
			seen++

			if c.Inference != nil {
				t.Fatalf("pooled evidence: %+v", c.Inference)
			}
		}
	}

	if seen != 2 || rep.Err != nil {
		t.Fatalf("%+v", rep)
	}
}
