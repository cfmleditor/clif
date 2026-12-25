package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A .clif.json that does not parse was ignored without a word: `clif check`
// ran its default checks in place of the ones the config names and could pass,
// and `format -w` rewrote files in a style the project had not chosen.
func TestABrokenConfigIsReported(t *testing.T) {
	const page = "<cfif true>\n<cfset x = 1>\n</cfif>\n"

	for name, tc := range map[string]struct{ config, where string }{
		"syntax":     {"{\n  \"check\": {\"checks\": [\"scan\"]}\n", "line 2, column "},
		"wrong type": {"{\n  \"check\": {\"checks\": \"scan\"}\n}\n", "line 2, column "},
		"empty":      {"", "unexpected end of JSON input"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			config := filepath.Join(dir, "app", ".clif.json")
			file := filepath.Join(dir, "app", "page.cfm")

			if err := os.MkdirAll(filepath.Dir(config), 0o750); err != nil {
				t.Fatal(err)
			}

			// A good config further up does not stand in for it silently.
			for path, text := range map[string]string{config: tc.config, file: page, filepath.Join(dir, ".clif.json"): "{}"} {
				if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			for command, want := range map[string]int{"check -q": 2, "lint -q": 2, "format -w": 1, "unresolved": 0, "deps": 0, "graph --quiet": 0} {
				target := filepath.Dir(config)
				if command == "format -w" {
					target = file
				}

				out, code := runClif(t, dir, append(strings.Fields(command), target)...)
				if code != want {
					t.Errorf("clif %s: exit %d, want %d\n%s", command, code, want, out)
				}

				if !strings.Contains(out, ".clif.json: ") || !strings.Contains(out, tc.where) || strings.Count(out, "clif: ignoring") != 1 {
					t.Errorf("clif %s does not say once what is wrong and where (%s):\n%s", command, tc.where, out)
				}
			}

			if got, err := os.ReadFile(file); err != nil || string(got) != page {
				t.Errorf("the file was rewritten: %q, %v", got, err)
			}
		})
	}
}
