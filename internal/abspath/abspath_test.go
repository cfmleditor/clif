package abspath

import (
	"path/filepath"
	"runtime"
	"testing"
)

func TestARootedPathIsNotJoinedToTheBase(t *testing.T) {
	for _, c := range []struct {
		goos, p string
		want    bool
	}{
		{"linux", "/opt/x", true},
		{"linux", "opt/x", false},
		{"windows", "/opt/x", true},
		{"windows", `\opt\x`, true},
		{"windows", "opt/x", false},
		{"windows", "", false},
	} {
		if got := rootedFor(c.goos, c.p); got != c.want {
			t.Errorf("rootedFor(%s, %q) = %v, want %v", c.goos, c.p, got, c.want)
		}
	}

	base := filepath.FromSlash("/proj/app")
	if runtime.GOOS == "windows" {
		base = `C:\proj\app`
	}

	if got, want := From(base, "models"), filepath.Join(base, "models"); got != want {
		t.Errorf("From(%q, models) = %q, want %q", base, got, want)
	}

	want := filepath.FromSlash("/opt/cfml/vendor")
	if runtime.GOOS == "windows" {
		want = `C:\opt\cfml\vendor`
	}

	if got := From(base, "/opt/cfml/vendor"); got != want {
		t.Errorf("From(%q, /opt/cfml/vendor) = %q, want %q", base, got, want)
	}
}
