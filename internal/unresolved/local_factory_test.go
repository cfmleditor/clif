package unresolved

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

func TestCallbackRecordReceiver(t *testing.T) {
	for _, tc := range []struct {
		name, setup, record, gap string
		want                     bool
	}{
		{"shadow", "", "worker:new app.Worker()", "", false},
		{"local", "var service=new app.Worker();", "worker:service", "", true},
		{"direct", "", "worker:new app.Worker()", "", true},
		{"wrong key", "var service=new app.Worker();", "other:service", "", false},
		{"hidden", "", "worker:new app.PrivateWorker()", "", false},
		{"overwrite", "", "worker:new app.Worker()", "stack.worker=other;", false},
		{"reassigned", "var service=new app.Worker(); service=other;", "worker:service", "", false},
		{"duplicate", "", "worker:new app.Worker(),Worker:other", "", false},
		{"early return", "if(x){return other;}", "worker:new app.Worker()", "", false},
		{"chained constructor", "", "worker:new app.Worker().other()", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			page := filepath.Join(dir, "Use.cfc")

			src := `component {function run(){
 describe("test",()=>{
 var $make=(x)=>{` + tc.setup + `return {` + tc.record + `};};
 it("other",()=>{var stack=missing();});
 it("this",()=>{var stack=$make(1);` + tc.gap + `stack.worker.process();});
 });
 }}`
			if tc.name == "shadow" {
				src = strings.Replace(src, `it("this",()=>`, `it("this",($make)=>`, 1)
			}

			var files []string

			for n, body := range map[string]string{"Use.cfc": src, "app/Worker.cfc": "component {function process(){}}", "app/PrivateWorker.cfc": "component {private function process(){}}"} {
				p := filepath.Join(dir, n)
				if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
					t.Fatal(err)
				}

				if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}

				files = append(files, p)
			}

			rep := Scan(vfs.OS{}, files, []string{page}, &Options{Confidence: true, WorkspaceFolders: []string{dir}})
			for i := range rep.Calls {
				c := &rep.Calls[i]
				if c.Function != "process" {
					continue
				}

				if (c.Inference != nil) != tc.want || tc.want && (c.Inference.Policy != "factory-field" || c.Inference.Target != filepath.Join(dir, "app", "Worker.cfc")) {
					t.Fatalf("inference %+v", c.Inference)
				}

				return
			}

			t.Fatalf("missing diagnostic %+v", rep)
		})
	}
}
