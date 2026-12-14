package frameworkapi

import (
	"path/filepath"
	"testing"
)

// A stub's clif-stub URI names it again, and no other URI names a stub: not
// one of another scheme, one that climbs out of the stubs, or one for a file
// there is no stub of.
func TestAContentURINamesItsStub(t *testing.T) {
	p := filepath.Join(Root, "javaloader", "javaloader", "JavaLoader.cfc")

	u, ok := ContentURI(p)
	if !ok || u != "clif-stub:/javaloader/javaloader/JavaLoader.cfc" {
		t.Fatalf("ContentURI(%s) = %q %v", p, u, ok)
	}

	if !IsContentURI(u) {
		t.Errorf("%s is not taken for a content URI", u)
	}

	for _, same := range []string{u, "clif-stub:///javaloader/javaloader/JavaLoader.cfc"} {
		if back, ok := ContentPath(same); !ok || back != p {
			t.Fatalf("ContentPath(%s) = %q %v, want %s", same, back, ok, p)
		}
	}

	for _, bad := range []string{
		"file:///javaloader/javaloader/JavaLoader.cfc",
		"clif-stub:///javaloader/javaloader/Missing.cfc",
		"clif-stub:///../../etc/passwd",
		"clif-stub:///javaloader/../../../etc/passwd",
		"clif-stub://host/javaloader/javaloader/JavaLoader.cfc",
		"clif-stub:///",
	} {
		if got, ok := ContentPath(bad); ok {
			t.Errorf("ContentPath(%s) = %q, want none", bad, got)
		}
	}

	if _, ok := ContentURI("/tmp/x.cfc"); ok {
		t.Error("a path outside the stubs was given a content URI")
	}
}
