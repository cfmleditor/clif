package unresolved

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

func TestInferenceKeepsStrictFindings(t *testing.T) {
	for _, tc := range []struct {
		name, source, extra string
		want                int
	}{
		{"two methods", "item.getTitle();item.getBody();", "", 2},
		{"same method", "item.getTitle();item.getTitle();", "", 0},
		{"one method", "item.getTitle();", "", 1},
		{"rebound", "item=x;item.getTitle();item=y;item.getBody();", "", 0},
		{"typo", "item.getTitle();item.getBody();item.publshDraft();", "", 0},
		{"ambiguous", "item.getTitle();item.getBody();", "component{function getTitle(){} function getBody(){}}", 0},
		{"private", "item.getTitle();item.getSecret();", "", 0},
		{"chain", "item.getTitle().getBody();", "", 0},
		{"framework name", "rc.articleServiceBean.getTitle();", "", 1},
		{"bare", "getBody();", "", 1},
		{"repeated bare", "getBody();getBody();", "", 2},
		{"private bare", "getSecret();", "", 0},
		{"named", "articleService.getTitle();", "", 1},
		{"one name wins", "articleService.getTitle();", "component {function getTitle(){}}", 1},
		{"bare tie", "getBody();", "component {function getBody(){}}", 0},
		{"interface and implementation", "getBody();", "interface {public function getBody();}", 1},
		{"wrong owner", "var item=new Other();item.getBody();", "component {}", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			files := []string{}

			for file, body := range map[string]string{"ArticleService.cfc": "component{function getTitle(){} function getBody(){} private function getSecret(){}}", "Other.cfc": tc.extra, "Demo.cfc": "component { function run(item){" + tc.source + "} }"} {
				if body == "" {
					continue
				}

				path := filepath.Join(dir, file)
				if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}

				files = append(files, path)
			}

			opts := Options{keepUntypedHops: true, WorkspaceFolders: []string{dir}}
			target := []string{filepath.Join(dir, "Demo.cfc")}
			strict := Scan(vfs.OS{}, files, target, &opts)
			opts.Confidence = true

			audit := Scan(vfs.OS{}, files, target, &opts)
			if len(audit.Calls) != len(strict.Calls) || audit.Resolved != strict.Resolved || audit.Err != nil || len(strict.Calls) == 0 {
				t.Fatalf("strict %+v audit %+v", strict, audit)
			}

			count := 0

			for i := range audit.Calls {
				c := &audit.Calls[i]
				if strict.Calls[i].Inference != nil || c.Reason != strict.Calls[i].Reason {
					t.Fatal("changed strict result")
				}

				if c.Inference != nil {
					count++
					wantLevel := "high"

					switch tc.name {
					case "one method", "bare", "repeated bare", "interface and implementation":
						wantLevel = "low"
					case "named", "one name wins":
						wantLevel = "medium"
					}

					if c.Inference.Level != wantLevel {
						t.Errorf("got %+v, want %s", c.Inference, wantLevel)
					}

					if filepath.Base(c.Inference.Target) != "ArticleService.cfc" || c.Inference.Ownership != "unproven" {
						t.Fatal(c.Inference)
					}
				}
			}

			if count != tc.want {
				t.Fatalf("got %d, want %d: %+v", count, tc.want, audit.Calls)
			}
		})
	}
}

func TestConfidenceRuntimeEvidence(t *testing.T) {
	const (
		db = `component {
 function inspect(){
 if (structKeyExists(server,"lucee") || structKeyExists(server,"railo")) {
 return new DBInfo().getDatabaseType(datasource=getDatasource()).database_productName;
 }
 return new dbinfo(datasource=getDatasource()).version().database_productName;
 }
 }`
		watch = `component {
 function run(){
 var file=createObject("java","java.io.File").init("dir");
 listen(file.toPath());
 }
 function listen(required any path){
 arguments.path.register(watcher,events);
 arguments.path.toFile().listFiles();
 }
 }`
	)
	for _, tc := range []struct {
		name, body, engine, policy string
		want                       int
	}{
		{"guard", db, "", "engine-fallback", 1},
		{"lucee", db, "lucee", "", 0},
		{"inverted", strings.Replace(db, "if (", "if (!", 1), "", "", 0},
		{"mail", "component {function run(item){item.getCount();item.getBodyPart(0).getContent();}}", "", "java-chain", 1},
		{"isolated chain", "component {function run(item){item.getBodyPart(0).getContent();}}", "", "", 0},
		{"different receiver", "component {function run(item,other){other.getCount();item.getBodyPart(0).getContent();}}", "", "", 0},
		{"path", watch, "", "java-return", 3},
		{"different name", strings.ReplaceAll(watch, "file", "folder"), "", "java-return", 3},
		{"other caller", strings.Replace(watch, "listen(file", "relisten(file", 1), "", "", 0},
		{"native", "component {function run(item){item.entrySet();item.containsKey(1);}}", "", "native-methods", 2},
		{"single native", "component {function run(item){item.entrySet();}}", "", "native-name", 1},
		{"wrong type", strings.Replace(watch, "java.io.File", "other.File", 1), "", "", 0},
		{"wrong slot", strings.Replace(watch, "listen(file", "listen(other,file", 1), "", "", 0},
		{"replaced file", strings.Replace(watch, "listen(file", "file=other;listen(file", 1), "", "", 0},
		{"typo", strings.Replace(watch, "listFiles", "listFiels", 1), "", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			page := filepath.Join(dir, "Demo.cfc")

			sibling := filepath.Join(dir, "DBInfo.cfc")
			for file, src := range map[string]string{page: tc.body, sibling: "component {function getDatabaseType(){}}"} {
				if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			opts := Options{
				Confidence: true, WorkspaceFolders: []string{dir}, keepUntypedHops: true,
				NativeEngine: tc.engine,
			}
			rep := Scan(vfs.OS{}, []string{page, sibling}, []string{page}, &opts)
			count := 0

			for i := range rep.Calls {
				if inf := rep.Calls[i].Inference; inf != nil {
					count++

					if inf.Policy != tc.policy {
						t.Errorf("unexpected inference %+v", inf)
					}
				}
			}

			if count != tc.want || rep.Err != nil || len(rep.Calls) == 0 {
				t.Fatalf("got %d, want %d: %+v", count, tc.want, rep.Calls)
			}
		})
	}
}

func TestInferenceProximity(t *testing.T) {
	a := annotator{file: "app/Demo.cfc"}
	sibling := Candidate{File: "app/Service.cfc", Confidence: ConfidenceLow}
	distant := Candidate{File: "other/Service.cfc", Confidence: ConfidenceLow}

	c := Call{CandidateCount: 2, Candidates: []Candidate{sibling, distant}}
	if got := a.preferredSource(&c); got == nil || got.File != sibling.File || len(got.Basis) == 0 {
		t.Fatal(got)
	}

	c.CandidateCount++
	if got := a.preferredSource(&c); got != nil {
		t.Fatal("truncated list", got)
	}

	c.Candidates = append(c.Candidates, Candidate{File: "app/Another.cfc"})
	if got := a.preferredSource(&c); got != nil {
		t.Fatal("second sibling after name-ranked candidates", got)
	}
}
