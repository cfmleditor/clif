package parser

import (
	"slices"
	"strings"
	"testing"
)

// Each source has a ^ at the end of the function's name, a ¦ before each place
// the call names the argument title, and the variable it passes in [[ ]].
func TestArgumentPassed(t *testing.T) {
	for _, src := range []string{
		`save^( ¦title="a" )`,
		`save^( 1, ¦Title = 2 )`,
		`save^( ¦title: 1 )`,
		"save^(\n\tcount=max( 1, 2 ), // why\n\t¦title=1 )",
		`save^( a={ title: 1 }, ¦title=2 )`,
		`save^( "¦title"=2 )`,
		`save^( title )`,
		`save^( title & "a=" )`,
		`save^( title )( title=1 )`,
		`save^( a={ title: 1 } )`,
		`save^( [ title=1 ] )`,
		`save^( x ? title : 1 )`,
		`save^( a=title )`,
		`save^( x.title=1 )`,
		`save^( g( a, title=1 ) )`,
		`save^( [ a, title=1 ] )`,
		`save^( function(){ title=1; } )`,
		`save^; save( title=1 )`,
		`save^( title`,
		`save^`,
		`save^( argumentCollection={ a: 1, ¦title: 2 } )`,
		`save^( argumentCollection={ "¦title": 2 }, ¦title=3 )`,
		`save^( argumentCollection="#{ ¦title: 2 }#" )`,
		`save^( argumentCollection={ a: { title: 1 } } )`,
		`save^( argumentCollection = [[args]] )`,
		`save^( argumentCollection="#[[local.args]]#", ¦title=1 )`,
		`save^( argumentCollection=args.copy() )`,
		`save^( argumentCollection=`,
		`o[ "save^" ]( ¦title=1 )`,
		`o[ "save^" ]; f( title=1 )`,
		`invoke( o, "save^", { ¦title: 1 } )`,
		`invoke( o, "save^", [[args]] )`,
		`invoke( o, "save^" ); f( title=1 )`,
		`map( save^, { title: 1 } )`,
		`<cfinvoke component="A" method="save^" ¦title="1" returnvariable="title">`,
		`<cfinvoke ¦title="1" component="A" method=save^>`,
		`<cfinvoke component="A" method="save^" argumentCollection="#[[args]]#">`,
		`<cfinvoke component="A" method="save^" argumentCollection="#{ ¦title: 1 }#">`,
		"<cfinvoke component=\"A\" method=\"save^\">\n<!--- <cfinvokeargument name=\"title\"> --->\n<cfinvokeargument name=\"a\" value=\"title\">\n<cfinvokeargument name=\"¦title\" value=\"1\">\n</cfinvoke><cfinvokeargument name=\"title\">",
		`<cfinvoke component="A" method="save^" /><cfinvokeargument name="title"></cfinvoke>`,
		`<cfinvoke component="A" method="save^"><cfinvoke method="b"><cfinvokeargument name="title"></cfinvoke>`,
		`<cfinvoke component="A" method="save^"><cfinvokeargument name="title">`,
		`<cfinvoke title="1" method="b"><cfset x = save^>`,
		`<cfif save^>`,
	} {
		var (
			want PassedArgument
			text strings.Builder
			end  int
		)

		for rest := src; rest != ""; {
			switch {
			case strings.HasPrefix(rest, "^"):
				end, rest = text.Len(), rest[1:]
			case strings.HasPrefix(rest, "¦"):
				want.At, rest = append(want.At, text.Len()), rest[len("¦"):]
			case strings.HasPrefix(rest, "[["):
				want.Collection[0], rest = text.Len(), rest[2:]
			case strings.HasPrefix(rest, "]]"):
				want.Collection[1], rest = text.Len(), rest[2:]
			default:
				text.WriteByte(rest[0])
				rest = rest[1:]
			}
		}

		got := ArgumentPassed(text.String(), end, "title")
		slices.Sort(got.At)

		if !slices.Equal(got.At, want.At) || got.Collection != want.Collection {
			t.Errorf("%s\n got %v\nwant %v", src, got, want)
		}
	}

	// The tag's own attribute is no argument.
	if got := ArgumentPassed(`<cfinvoke component="A" method="save">`, 36, "component"); got.At != nil {
		t.Errorf("component = %v", got.At)
	}
}
