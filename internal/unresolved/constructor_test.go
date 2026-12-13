package unresolved

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

func TestConstructorTypeConflict(t *testing.T) {
	for _, tc := range []struct {
		name, extra, access string
		want                bool
	}{
		{"one constructor", "", "", true},
		{"another constructor", "new Indexer(new Other());", "", false},
		{"runtime construction", `getInstance("Indexer");`, "", false},
		{"missing argument", "new Indexer();", "", false},
		{"unknown argument", "new Indexer(arguments.unknown);", "", false},
		{"private method", "", "private", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			page := filepath.Join(dir, "Indexer.cfc")

			var files []string

			for name, src := range map[string]string{
				"Indexer.cfc": `component accessors="true" {
 property name="store" type="Indexer";
 function init(required store){
 variables.store=arguments.store;
 }
 function run(){
 variables.store.getNormalizedId();
 variables.store.typo();
 }
 }`,
				"Store.cfc": `component {
 ` + tc.access + ` function getNormalizedId(){}
 function build(){
 new Indexer(this); ` + tc.extra + `
 }
 }`,
				"Other.cfc": `component { function getNormalizedId(){} }`,
			} {
				p := filepath.Join(dir, name)
				if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
					t.Fatal(err)
				}

				files = append(files, p)
			}

			opt := Options{InferArgs: true, WorkspaceFolders: []string{dir}}
			strict := Scan(vfs.OS{}, files, []string{page}, &opt)
			opt.Confidence = true

			report := Scan(vfs.OS{}, files, []string{page}, &opt)
			if strict.Err != nil || report.Err != nil || len(report.Calls) != 2 || len(strict.Calls) != 2 {
				t.Fatalf("%+v %+v", strict, report)
			}

			opt.InferArgs = false

			disabled := Scan(vfs.OS{}, files, []string{page}, &opt)
			if disabled.Err != nil || len(disabled.Calls) != 2 || disabled.Calls[0].Inference != nil || disabled.Calls[1].Inference != nil {
				t.Fatalf("disabled: %+v", disabled)
			}

			for i, c := range report.Calls {
				want := tc.want && c.Function == "getNormalizedId"
				if (c.Inference != nil) != want || c.Reason != strict.Calls[i].Reason {
					t.Fatalf("%+v", c)
				}

				if want && (c.Inference.Target != filepath.Join(dir, "Store.cfc") || c.Inference.Level != ConfidenceLow || c.Inference.Policy != "constructor-argument") {
					t.Fatal(c.Inference)
				}
			}
		})
	}
}
