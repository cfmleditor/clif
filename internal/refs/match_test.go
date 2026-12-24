package refs

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/vfs"
)

// TestMatcherFollowsACallAsTheReportDoes: each line of Use.cfc is one call of
// save, and what a search for Svc.save says of it. The search missed the calls
// on what another call returns, a bare call to an inherited method, and an
// untyped receiver in a file that declares a save of its own, and it took a call
// on what one of Svc's methods returns for one on Svc.
func TestMatcherFollowsACallAsTheReportDoes(t *testing.T) {
	const (
		yes   = "reference"
		maybe = "candidate"
		no    = "not one"
	)

	lines := []struct{ code, want string }{
		{"new Svc().save();", yes},
		{"var s = new Svc(); s.save();", yes},
		{"get().save();", yes},
		{"other().svc().save();", yes},
		{"var s2 = new Svc(); s2.other().save();", no},
		{"other().save();", no},
		{"var o = new Other(); o.save();", no},
		{"arguments.x.save();", maybe},
		{"get().unknown().save();", maybe},
		{"var m = new models.Svc(); m.save();", maybe},
		{"new models.Gone().save();", no},
		{"if ( x ){ var e = new Svc(); } else { var e = new Other(); } e.save();", yes}, // on either
		{"var p = new Plain(); p.save();", maybe},                                       // Plain has none: read wrongly, or a mistake
		{"save();", no},                                                                 // its own
	}

	var body strings.Builder
	for _, l := range lines {
		body.WriteString(l.code + "\n")
	}

	src := "component {\nfunction f( x ){\n" + body.String() + "}\nfunction save(){}\nSvc function get(){}\nOther function other(){}\n}\n"

	dir := t.TempDir()
	for name, text := range map[string]string{
		"Svc.cfc":   "component { function save(){} Other function other(){} any function unknown(){} }",
		"Other.cfc": "component { function save(){} Svc function svc(){} }",
		"Sub.cfc":   "component extends=\"Svc\" { function a(){\nsave();\n} }",
		"Plain.cfc": "component { }",
		"Use.cfc":   src,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	opts := Options{FuncName: "save", SourceFile: filepath.Join(dir, "Svc.cfc"), Resolver: testResolver(dir)}
	got := map[string]string{}

	for _, e := range Find(vfs.OS{}, []string{dir}, &opts) {
		verdict := maybe
		if e.Resolved {
			verdict = yes
		}

		got[fmt.Sprintf("%s:%d", filepath.Base(e.File), e.Line)] = verdict
	}

	for i, l := range lines {
		g := got[fmt.Sprintf("Use.cfc:%d", i+2)]
		if g == "" {
			g = no
		}

		if g != l.want {
			t.Errorf("%s is %s, want %s", l.code, g, l.want)
		}
	}

	if got["Sub.cfc:1"] != yes {
		t.Errorf("a bare call to the inherited save is %q, want %s", got["Sub.cfc:1"], yes)
	}

	// By name alone, a call within the file declaring the function counts.
	entries, _ := FindCalls(vfs.OS{}, []string{dir}, "save", opts.Resolver)
	if !slices.ContainsFunc(entries, func(e Entry) bool { return filepath.Base(e.File) == "Use.cfc" && int(e.Line) == len(lines)+1 }) {
		t.Error("a search by name misses the call in the file that declares it")
	}
}
