package unresolved

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

func TestUnregisteredWireBoxModel(t *testing.T) {
	const (
		policy    = `this.modelNamespace="tools"; this.autoMapModels=false;`
		injection = `property name="worker" inject="Worker@tools";`
		model     = `component { public function prepare(){} public function send(){} }`
	)
	for _, tc := range []struct {
		name, config, property, body, source, extra string
		want                                        bool
	}{
		{"local model", policy, injection, "worker.prepare();", model, "", true},
		{"nested module", policy, injection, "worker.prepare();", model, "commands/ModuleConfig.cfc", false},
		{"duplicate", policy, injection, "worker.prepare();", model, "models/sub/Worker.cfc", false},
		{"duplicate namespace", policy, injection, "worker.prepare();", model, "another/ModuleConfig.cfc", false},
		{"disabled", policy + "this.disabled=true;", injection, "worker.prepare();", model, "", false},
		{"unknown policy", `this.modelNamespace="tools";this.autoMapModels=flag;`, injection, "worker.prepare();", model, "", false},
		{"different namespace", policy, `property name="worker" inject="Worker@other";`, "worker.prepare();", model, "", false},
		{"explicit broken map", policy + `function configure(){binder.map("Worker@tools").to("missing.Worker");}`, injection, "worker.prepare();", model, "", false},
		{"private", policy, injection, "worker.prepare();", `component {function prepare(){} private function send(){} }`, "", false},
		{"one method", policy, injection, "", model, "", false},
		{"wrong method", policy, injection, "worker.prepare(); worker.typo();", model, "", false},
		{"overwritten", policy, injection, "worker=unknown;worker.prepare();", model, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			page := filepath.Join(dir, "commands", "Demo.cfc")

			sources := map[string]string{
				"ModuleConfig.cfc":  "component {" + tc.config + "}",
				"models/Worker.cfc": tc.source,
				"Other.cfc":         "component {function send(){}}",
				"commands/Demo.cfc": "component {\n" + tc.property + "\nfunction run(){\n" + tc.body + "\nworker.send();\n}\n}",
			}
			if tc.extra != "" {
				sources[tc.extra] = model
				if strings.HasSuffix(tc.extra, "ModuleConfig.cfc") {
					sources[tc.extra] = sources["ModuleConfig.cfc"]
					if tc.extra == "commands/ModuleConfig.cfc" {
						sources[tc.extra] = "component {}"
					}
				}
			}

			files := writeWireBoxFixture(t, dir, sources)
			opt := Options{WorkspaceFolders: []string{dir}}
			strict := Scan(vfs.OS{}, files, []string{page}, &opt)
			opt.Confidence = true

			report := Scan(vfs.OS{}, files, []string{page}, &opt)
			if strict.Err != nil || report.Err != nil || len(strict.Calls) != len(report.Calls) {
				t.Fatal(strict, report)
			}

			found := false

			for i := range report.Calls {
				c := &report.Calls[i]
				if c.Reason != strict.Calls[i].Reason {
					t.Fatal(c)
				}

				inf := c.Inference
				if inf == nil || inf.Policy != "wirebox-model" {
					continue
				}

				if !tc.want || inf.Target != filepath.Join(dir, "models", "Worker.cfc") || inf.Level != ConfidenceLow || inf.Ownership != "unproven" {
					t.Fatal(c, inf)
				}

				if c.Function == "send" {
					if len(c.MethodEvidence.PossibleTargets) != 2 {
						t.Fatal(c.MethodEvidence)
					}

					found = true
				}
			}

			if found != tc.want {
				t.Fatalf("%+v", report.Calls)
			}
		})
	}
}

func writeWireBoxFixture(t *testing.T, dir string, sources map[string]string) []string {
	t.Helper()

	var files []string

	for name, src := range sources {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}

		files = append(files, p)
	}

	return files
}
