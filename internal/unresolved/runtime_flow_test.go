package unresolved

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

func TestRuntimeFlowEvidence(t *testing.T) {
	const (
		key    = `idKey=uCase("lucee-storage:session:" & cfid & ":" & application.applicationName);`
		lookup = `saved=cacheGet(id=idKey,cacheName="store");`
		read   = `result=saved.getValue().get(k).getValue().getTime(); prev=saved.lastModified();`
		watch  = `variables.events=createObject("java","java.nio.file.StandardWatchEventKinds");`
		loop   = `for(var e in arguments.key.pollEvents()){`
		calls  = `var kind=e.kind(); if(kind!=variables.events.OVERFLOW){e.context();kind.name();}`
		path   = `component {function start(){var dir=createObject("java","java.io.File").init("x"); visit(dir.toPath());}
 function visit(path){arguments.path.register(watcher,events);var files=arguments.path.toFile().listFiles();for(var f in files){f.toPath();}}}`
	)

	handler := func(body string) string { return "component {function handle(key){\n" + body + "\n}}" }
	for _, tc := range []struct {
		name, engine, body string
		want               int
	}{
		{"storage", "", key + lookup + read, 1},
		{"split", "", key + lookup + "result=saved.getValue().get(k)\n.getValue();", 2},
		{"adobe", "adobe", key + lookup + read, 0},
		{"ordinary cache", "", "idKey='x';" + lookup + read, 0},
		{"replaced", "", key + lookup + "saved=other;" + read, 0},
		{"wrong chain", "", key + lookup + "saved.getValue(1).get(k);", 0},
		{"watch", "", handler(watch + loop + calls + "}"), 3},
		{"missing kinds", "", handler(loop + calls + "}"), 0},
		{"after loop", "", handler(watch + loop + "}" + calls), 0},
		{"reassigned", "", handler(watch + loop + "e=other;" + calls + "}"), 0},
		{"unrelated constants", "", handler(watch + loop + "e.kind();e.context();}"), 0},
		{"files", "", path, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := tc.body
			filename := "Demo.cfc"

			if !strings.HasPrefix(src, "component ") {
				src = "<cfscript>" + src + "</cfscript>"
				filename = "demo.cfm"
			}

			page := filepath.Join(t.TempDir(), filename)
			if err := os.WriteFile(page, []byte(src), 0o600); err != nil {
				t.Fatal(err)
			}

			other := filepath.Join(filepath.Dir(page), "Other.cfc")
			if err := os.WriteFile(other, []byte("component {function get(){}}"), 0o600); err != nil {
				t.Fatal(err)
			}

			files := []string{page, other}
			rep := Scan(vfs.OS{}, files, []string{page}, &Options{Confidence: true, keepUntypedHops: true, NativeEngine: tc.engine})
			got := 0

			for i := range rep.Calls {
				if inf := rep.Calls[i].Inference; inf != nil && (inf.Policy == "java-watch" || inf.Policy == "lucee-storage") {
					got++
				}
			}

			if rep.Err != nil || got != tc.want {
				t.Fatalf("got %d want %d %+v", got, tc.want, rep.Calls)
			}
		})
	}
}
