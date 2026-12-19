package parser

import "testing"

// A third-party class brought in by `import java:` is no CFC to go looking for.
func TestReviewImportedJavaClassIsNotAComponent(t *testing.T) {
	for src, want := range map[string]string{
		"import java:org.apache.commons.lang3.StringUtils;\ncomponent { s = new StringUtils(); }": "$any",
		"import java:java.util.UUID;\ncomponent { s = new UUID(); }":                              "java.util.UUID",
	} {
		refs := ParseComponentRefs(testURI, src)

		got := ""

		for _, r := range refs {
			if r.Variable == "s" {
				got = r.Component
			}
		}

		if got != want {
			t.Errorf("%q: s is %q, want %q (%+v)", src[:40], got, want, refs)
		}
	}
}

func TestReviewReparseDropsIndexedLocals(t *testing.T) {
	src := "component { function f(k) { var st = {}; st[k] = new models.A(); st[k].load().save(); } }"
	pr := ParseWithOptions(testURI, src, &ParseOptions{ExtractCalls: true})

	if len(pr.indexedLocals) == 0 {
		t.Fatal("the sample records no indexed local")
	}

	pr.Content = "component { function f(k) { var st = {}; st[k].load().save(); } }"
	pr.reparseShallow()

	if len(pr.indexedLocals) != 0 {
		t.Errorf("indexed locals kept from the old content: %v", pr.indexedLocals)
	}
}

func TestReviewOnlyAJavaTypeArgumentIsSoft(t *testing.T) {
	for match, want := range map[string]bool{
		`createObject("java","$1")`:                 true,
		`createObject( 'java', '$1' )`:              true,
		`createObject("component","javaloader.$1")`: false,
		// A regular expression's match, as a config writes it.
		`createObject\s*\(\s*['\"]java['\"]\s*,\s*['\"](.+?)['\"]\s*\)`: true,
		`createObject\("component",\s*"model.java.(\w+)"\)`:             false,
	} {
		r := &Resolver{Match: match, Prefix: "createObject"}
		if got := r.IsSoft(); got != want {
			t.Errorf("IsSoft(%s) = %v, want %v", match, got, want)
		}
	}
}
