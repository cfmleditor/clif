package server

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/path"
)

// Completion after a dot that starts its line, where a chain goes on from the
// lines above, and after `new` in code with no semicolons, whose comments the
// look back for the statement reads over. "|" is the cursor.
func TestCompletionGoesOnFromTheLinesAbove(t *testing.T) {
	for _, c := range []struct {
		code string
		want string // a label, "" for none of the two
	}{
		{"svc\n\t\t\t.|", "load"},
		{"svc\n\t\t\t.lo|", "load"},
		{"x = variables.keep\n\n\t\t\t.|", "load"},
		{"svc.next()\n\t\t\t.|", "load"},
		{"svc.next()\n\t\t\t// the first\n\t\t\t.|", "load"},
		{"svc.next()\n\t\t\t// not of other\n\t\t\t.|", "load"},
		{"svc.next() // not of other\n\t\t\t.lo|", "load"},
		{"svc.next()\n\t\t\t/* not of other */\n\t\t\t.|", "load"},
		{"other\n\t\t\t.|", "stop"},
		{"// the application's own\n\t\tx = new Tar|", "Target"},
		{"// the application's own\n\t\tx = new \"Tar|\"()", "Target"},
		{"x = \"a new Tar|\"", ""},
	} {
		dir := t.TempDir()
		s := newTestServer()

		for name, text := range map[string]string{
			"Target.cfc": "component {\n\tTarget function next() { return this; }\n\tfunction load() {}\n}",
			"Other.cfc":  "component {\n\tfunction stop() {}\n}",
		} {
			file := filepath.Join(dir, name)
			if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}

			openDoc(t, s, path.ToURI(file), text)
		}

		src := "component {\n\tfunction init() {\n\t\tvariables.keep = new Target()\n\t}\n\tfunction f() {\n\t\tvar svc = new Target()\n\t\tvar other = new Other()\n\t\t" + c.code + "\n\t}\n}"
		at := strings.IndexByte(src, '|')
		src = src[:at] + src[at+1:]
		docURI := path.ToURI(filepath.Join(dir, "A.cfc"))
		openDoc(t, s, docURI, src)

		labels := labelsAt(t, s, string(docURI), strings.Count(src[:at], "\n"), at-strings.LastIndexByte(src[:at], '\n')-1)

		for _, label := range []string{"load", "stop", "Target"} {
			if got := slices.Contains(labels, label); got != (label == c.want) {
				t.Errorf("%q: %s offered: %v, among %d", c.code, label, got, len(labels))
			}
		}
	}
}
