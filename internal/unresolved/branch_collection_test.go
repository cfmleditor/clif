package unresolved

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

func TestConditionalLoopSource(t *testing.T) {
	for _, tc := range []struct {
		name, branch, body string
		want               bool
	}{
		{"mutated", "[cfg.one(id)];arrayAppend(targets,new Other())", "return v;", false},
		{"private", "[cfg.one(id)]", "return v;", false},
		{"agree", "[cfg.one(id)]", "return v;", true},
		{"different", "[cfg.one(id)]", "return new Other();", false},
		{"unknown", "[cfg.missing(id)]", "return v;", false},
		{"different receiver", "[other.one(id)]", "return v;", false},
		{"rebound", "[cfg.one(id)]", "v=other;return v;", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			page := filepath.Join(dir, "Use.cfc")

			var files []string

			for n, body := range map[string]string{
				"Use.cfc": `component {function go(cfg){
 var targets=all?cfg.many():` + tc.branch + `;
 for(var row in targets){row.hosts();}
 }}`,
				"Choice.cfc": "component {function hosts(){}}",
				"Other.cfc":  "component {function hosts(){}}",
				"Config.cfc": `component {
 public array function many(){
 var out=[];
 for(var name in raw){arrayAppend(out,new Choice(name));}
 return out;
 }
 public any function one(id){
 for(var v in many()){if(v.id()==id){` + tc.body + `}}
 throw("missing");
 }
 }`,
			} {
				if tc.name == "private" {
					body = strings.Replace(body, "public any function one", "private any function one", 1)
				}

				p := filepath.Join(dir, n)
				if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}

				files = append(files, p)
			}

			rep := Scan(vfs.OS{}, files, []string{page}, &Options{Confidence: true, WorkspaceFolders: []string{dir}})
			for i := range rep.Calls {
				c := &rep.Calls[i]
				if c.Function == "hosts" {
					if (c.Inference != nil) != tc.want || tc.want && c.Inference.Target != filepath.Join(dir, "Choice.cfc") {
						t.Fatalf("inference %+v", c.Inference)
					}

					return
				}
			}

			t.Fatalf("missing diagnostic %+v", rep)
		})
	}
}
