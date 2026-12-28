package parser

import (
	"slices"
	"strings"
	"testing"
)

func TestStructKeys(t *testing.T) {
	for _, tt := range []struct {
		name, src, path, want string
	}{
		{"literal", `s = { a: 1, "b" = 2, 'c': f( { x: 1 }, [ { y: 2 } ] ), d: function( q ){ return { z: 1 }; } };`, "", "a b c d"},
		{"set and read", `s.a = 1; s[ "b" ] = s?.c; f( s.d.e );`, "", "a b c d"},
		{"once, as first written", `s = { userId: 1 }; s.USERID = 2;`, "", "userId"},
		{"methods are none", `s.append( {} ); s.a.len(); s.each ( f );`, "", "a"},
		{"struct functions", `structKeyExists( s, "a" ); structInsert( s, 'b', 1 ); s.keyExists( "c" ); foo( s, "no" );`, "", "a b c"},
		{"inside a literal", `s = { a: { b: 1, c: { d: 1 } }, e: { no: 1 } };`, "a", "b c"},
		{"inside, set", `s.a.b = 1; s.a = { c: 1 }; s.x.no = 1; s[ "a" ].d = 2;`, "a", "b c d"},
		{"two inside", `s = { a: { b: { c: 1 } } }; s.a.b.d = 1;`, "a.b", "c d"},
		{"not plain names", `s = { "a b": 1, "": 2, "#k#": 3 }; s[ "1x" ] = 1; s[ k ] = 2; s[ "a" & i ] = 1;`, "", ""},
		{"compared is not given", `if ( s == { a: 1 } ) {}`, "", ""},
		{"comments", `s = { /* no: 1, */ a: 1, // b: 2
			c: 3 };`, "", "a c"},
		{"unfinished", `s = { a: 1, b: { c`, "", "a b"},
		{"ends there", `s.`, "", ""},
	} {
		var (
			uses []VarOccurrence
			path []string
		)

		for i := range tt.src {
			if tt.src[i] == 's' && (i == 0 || !IsWordChar(tt.src[i-1])) && (i+1 == len(tt.src) || !IsWordChar(tt.src[i+1])) {
				uses = append(uses, VarOccurrence{Start: i, End: i + 1})
			}
		}

		if tt.path != "" {
			path = strings.Split(tt.path, ".")
		}

		if got := StructKeys(tt.src, uses, path, -1); !slices.Equal(got, strings.Fields(tt.want)) {
			t.Errorf("%s: StructKeys(%q, %q) = %q, want %s", tt.name, tt.src, tt.path, got, tt.want)
		}
	}

	// The one being typed is no key yet.
	if got := StructKeys("s.a = 1; s.b", []VarOccurrence{{0, 1}, {9, 10}}, nil, 10); !slices.Equal(got, []string{"a"}) {
		t.Errorf("StructKeys gives %q, want a", got)
	}
}
