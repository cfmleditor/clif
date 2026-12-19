package resolve

import (
	"testing"

	"go.lsp.dev/uri"

	"github.com/cfmleditor/clif/internal/parser"
)

// `import java:` names a Java class as `new java:` does, so a stubbed one is
// its stub and an unstubbed one stays dynamic.
func TestReview654ImportedJavaClassKeepsItsStub(t *testing.T) {
	opts := &parser.ParseOptions{Resolvers: []parser.Resolver{BundledJavaStubResolver()}}

	for src, want := range map[string]string{
		"import java:org.jsoup.Jsoup;\ncomponent { s = new Jsoup(); }":       "org.jsoup.Jsoup",
		"import java:org.example.Nothing;\ncomponent { s = new Nothing(); }": "$any",
	} {
		pr := parser.ParseWithOptions(uri.File("/workspace/a.cfc"), src, opts)

		got := ""

		for _, ref := range pr.ComponentRefs {
			if ref.Variable == "s" {
				got = ref.Component
			}
		}

		if got != want {
			t.Errorf("%q: s is %q, want %q", src, got, want)
		}
	}
}
