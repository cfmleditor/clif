package parser

import "testing"

func TestNamedComponentIsolation(t *testing.T) {
	for _, src := range []string{
		`component name="part" {}`,
		`component {} component name="part"{} component name="PART"{}`,
		`component {} component name="part"{`,
		`component {} component /* name="part" */ name="other"{}`,
		`<cfcomponent></cfcomponent><!--- <cfcomponent name="part"></cfcomponent> --->`,
		`<cfcomponent></cfcomponent><cfcomponent name="part">`,
	} {
		if _, _, ok := SubcomponentBounds(src, "part"); ok {
			t.Errorf("unexpected component in %s", src)
		}
	}
}
