package parser

import (
	"strings"
	"testing"
)

func TestReadMarkupTag(t *testing.T) {
	for _, tc := range []struct{ tag, rest, attrs string }{
		{`<a href="#" class="x">`, `#name#</a>`, `href=#|class=x`},
		{`<a href="#top" title="#t#">`, ``, `href=#top|title=#t#`},
		{`<a title="#f("a>b")#" id=x>`, ``, `title=#f("a>b")#|id=x`},
		{`<a x=#f("a>b")# id=y>`, ``, `x=#f("a>b")#|id=y`},
		{`<input <cfif a>checked</cfif> name="q">`, ``, `name=q`},
		{`<input <cfif a eq "x">value="1"<cfelse>value="2"</cfif>>`, ``, `value=1|value=2`},
		{`<form <!--- a > ---> method="post">`, ``, `method=post`},
		{`<a title="a""b">`, ``, `title=a`},
		{`<a href=#>`, `text</a> #x#`, ``},
		{`<br/>`, ``, ``},
		{`<cfset x=listAppend(x,"last"," ")/>`, `<a title="t">`, ``},
		{`<a value=v/>`, ``, `value=v`},
	} {
		var got []string

		s := tc.tag + tc.rest
		from := strings.IndexAny(s, " />")
		end := ReadMarkupTag(s, from, func(a MarkupAttr) { got = append(got, a.Name+"="+s[a.ValStart:a.ValEnd]) })

		if end != len(tc.tag)-1 {
			t.Errorf("ReadMarkupTag(%q) ends at %d, want %d", s, end, len(tc.tag)-1)
		}

		if tc.attrs != "" && strings.Join(got, "|") != tc.attrs {
			t.Errorf("ReadMarkupTag(%q) read %q, want %q", s, strings.Join(got, "|"), tc.attrs)
		}
	}
}

func TestReadMarkupTagUnclosed(t *testing.T) {
	var got []string

	s := `<a title="#x#`
	end := ReadMarkupTag(s, 2, func(a MarkupAttr) { got = append(got, s[a.ValStart:a.ValEnd]) })

	if end != -1 || len(got) != 1 || got[0] != "#x#" {
		t.Errorf("ReadMarkupTag(%q) = %d %q, want -1 and the rest as the value", s, end, got)
	}
}
