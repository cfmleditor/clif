package parser

import (
	"strings"
	"testing"
)

func TestNamedArgument(t *testing.T) {
	for text, want := range map[string]bool{
		"( ¦title=\"a\" )":  true,
		"( 1, ¦Title = 2 )": true,
		"( ¦title: 1 )":     true,
		"(\n\tcount=max( 1, 2 ), // why\n\t¦title=1 )": true,
		"( a={ title: 1 }, ¦title=2 )":                 true,
		"( title )":                                    false,
		"( title & \"a=\" )":                           false,
		"( title )( title=1 )":                         false,
		"( a={ title: 1 } )":                           false,
		"( [ title=1 ] )":                              false,
		"( x ? title : 1 )":                            false,
		"( a=title )":                                  false,
		"( x.title=1 )":                                false,
		"( g( a, title=1 ) )":                          false,
		"( [ a, title=1 ] )":                           false,
		"( function(){ title=1; } )":                   false,
		"; save( title=1 )":                            false,
		"( title":                                      false,
		"":                                             false,
	} {
		wantAt := strings.Index(text, "¦")
		if got := NamedArgument(strings.Replace(text, "¦", "", 1), "title"); got != wantAt || want != (got >= 0) {
			t.Errorf("NamedArgument(%s) = %d, want %d", text, got, wantAt)
		}
	}
}
