package unresolved

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

func TestGetterReturnEvidence(t *testing.T) {
	const (
		relation = `component persistent="true" {property name="related" fieldtype="many-to-one" cfc="Article";}`
		one      = `component {function getRelated(){return new Article();}}`
		other    = `component {function getRelated(){return new Other();}}`
	)
	for _, tc := range []struct {
		name, body, first, second string
		want                      bool
	}{
		{"repeated", "item.getRelated().getTitle();item.getRelated().getTitle();", one, one, true},
		{"mixed", "item.getRelated().getTitle();item.getOther().getTitle();", one, one, false},
		{"relationship", "inComment.getRelated().getTitle();", relation, other, true},
		{"plural", "stat.getRelated().getTitle();", other, relation, true},
		{"consensus", "item.getRelated().getTitle();", one, one, true},
		{"conflict", "item.getRelated().getTitle();", one, other, false},
		{"private", "inComment.getRelated().hidden();", relation, other, false},
		{"rebound", "inComment=x;inComment=y;inComment.getRelated().getTitle();", relation, other, false},
		{"arguments", "inComment.getRelated(2).getTitle();", relation, other, false},
		{"required parameter", "inComment.getRelated().getTitle();", `component {function getRelated(required string id){return new Article();}}`, other, false},
		{"private getter", "inComment.getRelated().getTitle();", `component {private function getRelated(){return new Article();}}`, other, false},
		{"untyped", "item.getRelated().getTitle();", one, `component {function getRelated(){}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			page := filepath.Join(dir, "demo.cfm")
			article := filepath.Join(dir, "Article.cfc")

			var files []string

			for name, src := range map[string]string{
				"demo.cfm":    "<cfscript>" + tc.body + "</cfscript>",
				"Article.cfc": `component {function getTitle(){} private function hidden(){}}`,
				"Other.cfc":   `component {function getTitle(){}}`,
				"Comment.cfc": tc.first, "Stats.cfc": tc.second,
			} {
				path := filepath.Join(dir, name)
				if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
					t.Fatal(err)
				}

				files = append(files, path)
			}

			rep := Scan(vfs.OS{}, files, []string{page}, &Options{Confidence: true, WorkspaceFolders: []string{dir}})
			got := false

			for i := range rep.Calls {
				if inf := rep.Calls[i].Inference; inf != nil && inf.Policy == "getter-return" {
					if inf.Target != article || inf.Ownership != "unproven" {
						t.Fatalf("unexpected inference %+v", inf)
					}

					got = true
				}
			}

			if rep.Err != nil || len(rep.Calls) == 0 || got != tc.want {
				t.Fatalf("got %v want %v %+v", got, tc.want, rep.Calls)
			}
		})
	}
}

func TestGetterReturnStaysInApplication(t *testing.T) {
	dir := t.TempDir()
	page := filepath.Join(dir, "app", "demo.cfm")

	var files []string

	for name, src := range map[string]string{
		"app/demo.cfm":          "<cfscript>inComment.getRelated().getTitle();</cfscript>",
		"app/Application.cfc":   "component{}",
		"other/Application.cfc": "component{}",
		"other/Comment.cfc":     "component {function getRelated(){return new Article();}}",
		"other/Article.cfc":     "component {function getTitle(){}}",
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}

		files = append(files, path)
	}

	rep := Scan(vfs.OS{}, files, []string{page}, &Options{Confidence: true, WorkspaceFolders: []string{dir}})
	if rep.Err != nil || len(rep.Calls) == 0 {
		t.Fatalf("unexpected report %+v", rep)
	}

	for i := range rep.Calls {
		if inf := rep.Calls[i].Inference; inf != nil {
			t.Fatalf("unexpected inference %+v", inf)
		}
	}
}
