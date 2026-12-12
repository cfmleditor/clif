package frameworkapi

import "testing"

func TestDocumentationAndLegacyLoaderStubs(t *testing.T) {
	for _, name := range []string{"docbox.DocBox", "javaloader.JavaLoader"} {
		if Namespaced(name) == "" {
			t.Errorf("missing %s", name)
		}
	}

	if Namespaced("JavaLoader") != "" || Namespaced("DocBox") != "" {
		t.Error("bare names must not become global")
	}
}
