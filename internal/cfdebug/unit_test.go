package cfdebug

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSourceMatches(t *testing.T) {
	cases := []struct {
		src, want string
		match     bool
	}{
		{`/srv/www/index.cfm`, "index.cfm", true},
		{`/srv/www/admin/index.cfm`, "admin/index.cfm", true},
		{`C:\inetpub\wwwroot\Admin\Index.cfm`, "admin/index.cfm", true},
		{`C:\inetpub\wwwroot\admin\index.cfm`, `c:/inetpub/wwwroot/admin/index.cfm`, true},
		{`/srv/www/myindex.cfm`, "index.cfm", false},
		{`/srv/www/index.cfm`, "admin/index.cfm", false},
		{"", "index.cfm", false},
	}

	for _, c := range cases {
		if got := SourceMatches(c.src, c.want); got != c.match {
			t.Errorf("SourceMatches(%q, %q) = %v", c.src, c.want, got)
		}
	}
}

func TestSMAPMapsJavaLinesToTemplateLines(t *testing.T) {
	sm := parseSMAP("SMAP\nindex_cfm.java\nCFML\n*S CFML\n*F\n+ 1 index.cfm\n/srv/www/index.cfm\n2 inc.cfm\n" +
		"*L\n1#1,3:10\n4:20,2\n7#2:40\n*E\n")
	if sm == nil || sm.primary != "/srv/www/index.cfm" {
		t.Fatalf("smap = %+v", sm)
	}

	for out, in := range map[int]int{10: 1, 12: 3, 20: 4, 21: 4, 13: 0, 40: 0} {
		if got := sm.inputLine(out); got != in {
			t.Errorf("Java line %d -> %d, want %d", out, got, in)
		}
	}

	if parseSMAP("SMAP\nnothing here\n") != nil {
		t.Error("an SMAP with no line section parsed")
	}
}

func TestParsePath(t *testing.T) {
	segs, err := parsePath(`local.items[2]["first-name"].title`)
	if err != nil {
		t.Fatal(err)
	}

	want := []segment{
		{name: "local"},
		{name: "items"},
		{index: 2, isIndex: true},
		{name: "first-name", quoted: true},
		{name: "title"},
	}
	if !reflect.DeepEqual(segs, want) {
		t.Fatalf("segments = %+v", segs)
	}

	if pathString(segs) != `local.items[2]["first-name"].title` {
		t.Errorf("pathString = %s", pathString(segs))
	}

	for _, bad := range []string{"", "[1]", "a[", "a[x]", "a + b"} {
		if _, err := parsePath(bad); err == nil {
			t.Errorf("parsePath(%q) succeeded", bad)
		}
	}
}

func TestConditions(t *testing.T) {
	cases := []struct {
		cond, value string
		holds       bool
	}{
		{"url.id eq 5", "5", true},
		{"url.id eq 5", "5.0", true},
		{"url.id == 5", "6", false},
		{"url.id neq 5", "6", true},
		{"name is 'Ada'", "ada", true},
		{`name eq "Ada Lovelace"`, "ADA LOVELACE", true},
		{"count gt 9", "10", true}, // numerically, not as strings
		{"count lt 9", "10", false},
		{"count gte 10", "10", true},
		{"msg contains boom", "Big BOOM here", true},
		{"flag", "yes", true},
		{"flag", "0", false},
		{"flag", "false", false},
	}

	for _, c := range cases {
		cond, err := ParseCondition(c.cond)
		if err != nil {
			t.Fatalf("%s: %v", c.cond, err)
		}

		if got := cond.Holds(c.value); got != c.holds {
			t.Errorf("%s with %q = %v", c.cond, c.value, got)
		}
	}

	for _, bad := range []string{"", "a eq", "a foo b"} {
		if _, err := ParseCondition(bad); err == nil {
			t.Errorf("ParseCondition(%q) succeeded", bad)
		}
	}
}

func TestArgTypes(t *testing.T) {
	got := argTypes("(ILjava/lang/String;[J[[Lcoldfusion/runtime/Struct;DZ)Ljava/lang/Object;")
	want := []string{"I", "Ljava/lang/String;", "[J", "[[Lcoldfusion/runtime/Struct;", "D", "Z"}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("argTypes = %q", got)
	}

	if argTypes("()V") != nil {
		t.Error("a method with no parameters has some")
	}
}

func TestLocalPath(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "site", "admin", "index.cfm")

	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	maps := []PathMap{{Remote: `C:\inetpub\wwwroot`, Local: filepath.Join(root, "site")}}

	if got := localPath(`C:\InetPub\wwwroot\admin\index.cfm`, maps, nil); got != file {
		t.Errorf("mapped: %q", got)
	}

	if got := localPath(`/var/www/admin/index.cfm`, nil, []string{filepath.Join(root, "site")}); got != file {
		t.Errorf("by root: %q", got)
	}

	if got := localPath(`/var/www/other.cfm`, maps, []string{root}); got != "" {
		t.Errorf("found a file that is not there: %q", got)
	}
}

func TestIsCFMLPath(t *testing.T) {
	for p, want := range map[string]bool{
		"/a/index.cfm": true, `C:\a\User.CFC`: true, "x.cfml": true,
		"Foo.java": false, "": false, "cfindex2ecfm123": false,
	} {
		if IsCFMLPath(p) != want {
			t.Errorf("IsCFMLPath(%q) != %v", p, want)
		}
	}
}

func TestWholeNumber(t *testing.T) {
	cases := []struct{ typ, in, want string }{
		{"Double", "4.0", "4"},
		{"java.lang.Double", "1.0", "1"},
		{"Double", "4.5", "4.5"},
		{"Double", "1.0E10", "1.0E10"},
		{"BigDecimal", "4.0", "4.0"},
		{"Integer", "7", "7"},
	}
	for _, c := range cases {
		if got := wholeNumber(c.typ, c.in); got != c.want {
			t.Errorf("wholeNumber(%q, %q) = %q, want %q", c.typ, c.in, got, c.want)
		}
	}
}
