package unresolved

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

func TestRelocatedBaseEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, extra, body string
		want              int
		infer             bool
	}{
		{"complete", "", "super.setup();verify();", 1, true},
		{"partial", "", "super.setup();typo();", 1, false},
		{"private", "", "secret();", 1, false},
		{"ambiguous", "tests/Support/nested/Base.cfc", "verify();", 2, false},
		{"unrelated", "elsewhere/Base.cfc", "verify();", 1, true},
		{"missing chain", "broken", "verify();", 1, false},
		{"cycle", "cycle", "verify();", 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			page := "tests/Support/nested/cases/Spec.cfc"
			base := "tests/Support/Base.cfc"
			parent := "component {function setup(){} function verify(){} private function secret(){}}"

			sources := map[string]string{page: `component extends="tests.Base" {function run(){` + tc.body + `}}`, base: parent}
			switch {
			case tc.extra == "cycle":
				sources[base] = `component extends="Base" {function verify(){}}`
			case tc.extra == "broken":
				sources[base] = `component extends="missing.Parent" {function verify(){}}`
			case tc.extra != "":
				sources[tc.extra] = parent
			}

			var files []string

			for name, src := range sources {
				p := filepath.Join(dir, name)
				if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
					t.Fatal(err)
				}

				if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
					t.Fatal(err)
				}

				files = append(files, p)
			}

			for _, confidence := range []bool{false, true} {
				rep := Scan(vfs.OS{}, files, []string{filepath.Join(dir, page)}, &Options{Confidence: confidence, Candidates: true, WorkspaceFolders: []string{dir}})
				if rep.Err != nil || len(rep.Calls) != 1 || rep.Calls[0].Unchecked == 0 {
					t.Fatalf("missing base group %+v", rep)
				}

				c := rep.Calls[0]
				if tc.name == "partial" && (len(c.Candidates) == 0 || !strings.Contains(strings.Join(c.Candidates[0].Basis, " "), "typo")) {
					t.Error("missing unmatched method")
				}

				if len(c.Candidates) != tc.want || (c.Inference != nil) != (tc.infer && confidence) {
					t.Fatalf("candidates=%v inference=%+v", c.Candidates, c.Inference)
				}
			}
		})
	}
}

func TestBaseIncludesApplicationHelpers(t *testing.T) {
	for _, tc := range []struct {
		name, include, call string
		want                bool
	}{
		{"included", `include "auth.cfm";`, "checkAccess();", true},
		{"super", `include "auth.cfm";`, "super.checkAccess();", false},
		{"unrelated", `// include "auth.cfm";`, "checkAccess();", false},
		{"private", `include "auth.cfm";`, "hidden();", false},
		{"ambiguous", `include "auth.cfm"; include "other.cfm";`, "checkAccess();", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, "sample", "tests", "Support", "specs", "Spec.cfc")

			var files []string

			for name, src := range map[string]string{
				"sample/tests/Support/specs/Spec.cfc": `component extends="tests.Base" {function run(){super.setup();` + tc.call + `}}`,
				"sample/tests/Support/Base.cfc":       `component extends="wheels.Global" {function setup(){}}`,
				"wheels/Global.cfc":                   `component {include "/app/global/functions.cfm";}`,
				"sample/public/Application.cfc":       `component {this.mappings["/app"]=expandPath("../app");}`,
				"sample/app/global/functions.cfm":     "<cfscript>\n" + tc.include + "\n</cfscript>",
				"sample/app/global/auth.cfm":          "<cfscript>public function checkAccess(){} private function hidden(){}</cfscript>",
				"sample/app/global/other.cfm":         "<cfscript>public function checkAccess(){}</cfscript>",
			} {
				p := filepath.Join(dir, name)
				if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
					t.Fatal(err)
				}

				if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
					t.Fatal(err)
				}

				files = append(files, p)
			}

			rep := Scan(vfs.OS{}, files, []string{file}, &Options{Confidence: true, WorkspaceFolders: []string{dir}})
			if rep.Err != nil || len(rep.Calls) != 1 || (rep.Calls[0].Inference != nil) != tc.want {
				t.Fatalf("%+v", rep.Calls)
			}
		})
	}
}
