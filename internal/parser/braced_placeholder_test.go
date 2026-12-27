package parser

import (
	"slices"
	"testing"
)

// ${1} is what a routes template writes; in a resolver it was left as it stood.
func TestABracedPlaceholderIsFilledIn(t *testing.T) {
	rs := BuildResolverSet([]Resolver{{Match: "get$1($2)", Resolve: "a.${1}.${2:upper}.$1", Prefix: "get"}})
	if got := rs.Resolve("getUser(x)"); got != "a.User.X.User" {
		t.Errorf("componentResolver: %q", got)
	}

	prop := []PropertyResolver{{Match: "$1DAO", Resolve: "dao.${1}.${1:lower}", Attribute: "inject"}}
	if got := ResolveProperty(map[string]string{"inject": "UserDAO"}, prop); got != "dao.User.user" {
		t.Errorf("propertyResolver: %q", got)
	}
}

func TestPlaceholdersIn(t *testing.T) {
	if got := PlaceholdersIn("$x.$1.${2}.${3:lower}.$12.$"); !slices.Equal(got, []int{1, 2, 3, 12}) {
		t.Errorf("got %v", got)
	}
}
