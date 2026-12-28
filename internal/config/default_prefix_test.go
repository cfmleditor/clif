package config

import (
	"strings"
	"testing"
)

// A match with no prefix takes the name it starts with; it used to do nothing,
// and say nothing.
func TestAMatchWithNoPrefixTakesItsOwnName(t *testing.T) {
	for match, want := range map[string]string{
		`getBean("$1")`:      "getBean",
		"get$1()":            "get",
		"app.make( '$1' )":   "app.make",
		"_parent":            "_parent",
		"$1Service":          "",
		`getBean\("(\w+)"\)`: "",
	} {
		rule := Resolver{Match: match, Resolve: "$1"}
		if got := rule.Parser().Prefix; got != want {
			t.Errorf("%s: prefix %q, want %q", match, got, want)
		}

		rule.Prefix = "own"
		if got := rule.Parser().Prefix; got != "own" {
			t.Errorf("%s: prefix %q, want its own", match, got)
		}
	}
}

func TestAMatchThatCanHaveNoPrefixIsAProblem(t *testing.T) {
	problems := Problems([]byte(`{"componentResolvers": [
		{"match": "$1Service", "resolve": "a.$1"},
		{"match": "getBean(\"$1\")", "resolve": "$1"},
		{"call": {"function": "getX"}, "resolve": "$1"}
	]}`), "")
	if len(problems) != 1 || !strings.Contains(problems[0], `"componentResolvers[0]" has no "prefix"`) {
		t.Errorf("problems: %q", problems)
	}
}
