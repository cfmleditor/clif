package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// whereProject writes a small project into dir.
func whereProject(t *testing.T, dir string) {
	t.Helper()

	for name, text := range map[string]string{
		"Foo.cfc": `component {
	function go() { return this; }
	function helper() { return 1; }
	function me() { helper(); var x = new Foo(); x.go().nope(); }
}
`,
		"sub/Base.cfc":  `component { function inherited() { return 1; } }`,
		"sub/Child.cfc": `component extends="Base" { function use() { inherited(); var b = new Base(); b.inherited(); } }`,
		"Page.cfm":      "<cfset foo = new Foo()>\n<cfset foo.go()>\n<cfset b = new sub.Base()>\n<cfset b.inherited()>\n",
	} {
		file := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

var whereCommands = [][]string{
	{"unresolved"},
	{"unresolved", "--json"},
	{"lint"},
	{"scan"},
	{"deps"},
	{"refs", "go"},
	{"refs", "inherited"},
	{"refs", "Base"},
	{"graph", "--format", "jsonl"},
	{"check", "--checks", "lint,unresolved"},
}

// The folder a project lies in, and how the command line names it, say nothing
// about its code. A `#` in a folder's name was read as a runtime expression in
// the path `return this` answers, `deps .` and `refs x .` lost part of their
// answer, and a project named through a symlink had no files, which
// `clif check` passed.
func TestCommandsAnswerAlikeWhereverTheProjectIs(t *testing.T) {
	// The commands print the real path, and macOS's temp directory is a link.
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	plain := filepath.Join(base, "plain")
	whereProject(t, plain)

	type place struct{ name, cwd, arg, printed string }

	places := []place{
		{"dot", plain, ".", ""},
		{"relative", base, "plain", "plain" + string(filepath.Separator)},
	}

	for _, name := range []string{"a#b", "a@b", "a b", "a%20b", "é"} {
		dir := filepath.Join(base, name)
		whereProject(t, dir)

		places = append(places, place{name, dir, dir, dir + string(filepath.Separator)})
	}

	link := filepath.Join(base, "link")
	if err := os.Symlink(plain, link); err != nil {
		t.Logf("no symlinks here: %v", err)
	} else {
		places = append(places, place{"link", base, link, link + string(filepath.Separator)})
	}

	// Paths are left out of the comparison however they are spelled, and so
	// are the times and the progress line, which differ from run to run.
	timing := regexp.MustCompile(`[\d.]+(ns|µs|ms|s)\b|(?m)^.*\r.*$`)
	normal := func(out string, prefixes ...string) string {
		for _, p := range prefixes {
			for _, spelled := range []string{strings.ReplaceAll(p, `\`, `\\`), p, filepath.ToSlash(p)} {
				if spelled != "" {
					out = strings.ReplaceAll(out, spelled, "")
				}
			}
		}

		return timing.ReplaceAllString(out, "")
	}

	abs := plain + string(filepath.Separator)

	for _, command := range whereCommands {
		want, code := runClif(t, plain, append(command, plain)...)
		want = normal(want, abs)

		if want == "" {
			t.Fatalf("%v printed nothing", command)
		}

		for _, p := range places {
			got, gotCode := runClif(t, p.cwd, append(command, p.arg)...)

			got = normal(got, abs, p.printed, p.name+string(filepath.Separator))
			if got != want || gotCode != code {
				t.Errorf("%v from %s: exit %d, want %d\ngot:\n%s\nwant:\n%s", command, p.name, gotCode, code, got, want)
			}
		}
	}
}
