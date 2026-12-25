package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Under a config that names no workspacePaths, a run on one folder or file of
// the project looked components up from there alone, and reported a component
// elsewhere in the project as missing. Its config's directory is the project.
func TestANarrowedRunFindsTheProjectsComponents(t *testing.T) {
	project := filepath.Join(t.TempDir(), "shop")

	for name, text := range map[string]string{
		".clif.json":           "{}",
		"framework/one.cfc":    "component {\n\tfunction start(){ return 1; }\n}\n",
		"site/Application.cfc": "component extends=\"framework.one\" {\n\tfunction go(){ start(); var f = new framework.one(); f.start(); f.nope(); }\n}\n",
	} {
		path := filepath.Join(project, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for _, target := range []string{"site", "site/Application.cfc", "."} {
		for _, command := range []string{"lint", "check", "check --checks unresolved", "unresolved"} {
			out, _ := runClif(t, project, append(strings.Fields(command), target)...)

			if strings.Contains(out, "INVALID_EXTENDS_TARGET") || strings.Contains(out, "does not resolve") || strings.Contains(out, "does not exist") {
				t.Errorf("clif %s %s takes framework.one for missing:\n%s", command, target, out)
			}

			if strings.Contains(command, "unresolved") && !strings.Contains(out, "nope") {
				t.Errorf("clif %s %s does not report f.nope():\n%s", command, target, out)
			}
		}
	}
}
