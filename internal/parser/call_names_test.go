package parser

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.lsp.dev/uri"
)

// findNames are names a FindCalls parse is asked for in these tests: the
// resolver's framework readers' and a few that every file calls.
var findNames = []string{
	"view", "renderView", "setView", "announce", "processState", "hasMany", "belongsTo",
	"map", "to", "init", "includeUDF", "ComponentListPackageAsStruct", "dspObject_include",
	"get", "set", "len", "writeOutput",
}

// callKey is what a FindCalls parse must record of a call as ExtractCalls does.
type callKey struct {
	name, variable, caller string
	line, start, end       uint32
	span, this             bool
	chain                  string
}

func keysOf(calls []CallSite) []callKey {
	out := make([]callKey, 0, len(calls))
	for i := range calls {
		c := &calls[i]
		out = append(out, callKey{
			name: strings.ToLower(c.FuncName), variable: c.Variable, caller: c.Caller,
			line: c.Line, start: c.StartByte, end: c.EndByte, span: c.HasSpan, this: c.OnThis(),
			chain: strings.Join(c.Chain, "|"),
		})
	}

	slices.SortFunc(out, func(a, b callKey) int {
		if a.line != b.line {
			return int(a.line) - int(b.line)
		}

		if a.start != b.start {
			return int(a.start) - int(b.start)
		}

		return strings.Compare(a.name+a.variable, b.name+b.variable)
	})

	return out
}

// eachFixture runs f over every CFML file under testdata.
func eachFixture(t *testing.T, f func(path, file, content string)) {
	t.Helper()

	err := filepath.WalkDir("../../testdata", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() || !strings.HasSuffix(path, ".cfc") && !strings.HasSuffix(path, ".cfm") {
			return nil
		}

		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}

		f(path, "file:///x/"+filepath.ToSlash(path), string(data))

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A parse asked for some names' calls and not for every call records exactly
// the calls of those names an ExtractCalls parse records, each where it is
// written, with its receiver, chain and caller, in every fixture: script and
// tag, in <cfset>, <cfif> and <cfreturn>, inside #...# in output and in
// strings, and in a <script> block's interpolation. It is asked for the
// readers' names, and then for every name the file calls.
func TestFindCallsRecordsWhatExtractCallsRecordsOfThoseNames(t *testing.T) {
	n := 0

	eachFixture(t, func(path, file, content string) {
		extracted := ParseWithOptions(uri.URI(file), content, &ParseOptions{ExtractCalls: true, ScanAllScopes: true})

		every := []string{}
		for _, c := range extracted.AllCalls() {
			if !namedIn(every, c.FuncName) {
				every = append(every, c.FuncName)
			}
		}

		for _, names := range [][]string{findNames, every} {
			want := keysOf(extracted.CallsNamed(names...))
			got := keysOf(ParseWithOptions(uri.URI(file), content, &ParseOptions{FindCalls: names}).CallsWritten(names...))

			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s: FindCalls recorded\n%+v\nExtractCalls recorded\n%+v", path, got, want)
			}

			n += len(want)
		}
	})

	if n < 100 {
		t.Fatalf("only %d calls compared", n)
	}
}

// Recording a few names' calls changes nothing else a parse finds: its
// functions, scopes, refs, properties, links and instantiations are the
// plain parse's.
func TestFindCallsLeavesTheRestOfTheParseAlone(t *testing.T) {
	eachFixture(t, func(path, file, content string) {
		plain := Parse(uri.URI(file), content)
		found := ParseWithOptions(uri.URI(file), content, &ParseOptions{FindCalls: findNames})

		for _, c := range []struct {
			field     string
			got, want any
		}{
			{"Funcs", found.Funcs, plain.Funcs},
			{"Scopes", found.Scopes, plain.Scopes},
			{"ComponentRefs", found.ComponentRefs, plain.ComponentRefs},
			{"Properties", found.Properties, plain.Properties},
			{"Extends", found.Extends, plain.Extends},
			{"Links", found.Links, plain.Links},
			{"Instantiations", found.Instantiations, plain.Instantiations},
			{"FunctionSpans", found.FunctionSpans(), plain.FunctionSpans()},
			{"AllVars", found.AllVars(), plain.AllVars()},
		} {
			if !reflect.DeepEqual(c.got, c.want) {
				t.Errorf("%s: %s differs from the plain parse's:\n%+v\nwant\n%+v", path, c.field, c.got, c.want)
			}
		}

		for _, s := range plain.Scopes {
			got, _ := found.FuncRefs(s.Start, s.End)
			if want, _ := plain.FuncRefs(s.Start, s.End); !reflect.DeepEqual(got, want) {
				t.Errorf("%s: FuncRefs of %s differ:\n%+v\nwant\n%+v", path, s.Name, got, want)
			}
		}
	})
}

// A call is recorded once, where it is written: not where the function is
// declared, not in a comment, and not as text inside a string; a call inside
// a string's #...# is one.
func TestFindCallsRecordsOnlyCalls(t *testing.T) {
	src := "component {\n" +
		"\tfunction setView( view ) {}\n" +
		"\tfunction index( event ) {\n" +
		"\t\t// event.setView( \"old\" );\n" +
		"\t\tvar s = \"setView( 'quoted' )\";\n" +
		"\t\tevent.setView( \"new\" );\n" +
		"\t\treturn \"#renderView( 'partial' )#\";\n" +
		"\t}\n}\n"

	pr := ParseWithOptions("file:///t/h.cfc", src, &ParseOptions{FindCalls: []string{"setView", "renderView"}})

	var got []string
	for _, c := range pr.CallsWritten("setView", "renderView") {
		got = append(got, c.Variable+"."+c.FuncName+"@"+src[c.StartByte:c.EndByte])
	}

	want := []string{`event.setView@setView( "new" )`, `.renderView@renderView( 'partial' )`}
	if !slices.Equal(got, want) {
		t.Errorf("calls = %q, want %q", got, want)
	}

	if all := pr.AllCalls(); all != nil {
		t.Errorf("a FindCalls parse answers AllCalls with %d calls; it extracts none", len(all))
	}
}

// A reader asks whether a parse recorded a name's calls before it reads them
// from that parse: every call when it extracts calls, the names it was asked
// for when it finds some, none otherwise.
func TestRecordsCallsOfSaysWhichCallsAParseHolds(t *testing.T) {
	const src = "component { function f() { if ( structKeyExists( a, \"b\" ) ) a.b(); } }"

	all := ParseWithOptions("file:///t/A.cfc", src, &ParseOptions{ExtractCalls: true})
	some := ParseWithOptions("file:///t/A.cfc", src, &ParseOptions{FindCalls: []string{"StructKeyExists"}})
	none := Parse("file:///t/A.cfc", src)

	for _, c := range []struct {
		name  string
		pr    *ParseResult
		names []string
		want  bool
	}{
		{"extracts every call", all, []string{"structKeyExists", "b"}, true},
		{"finds the name, any case", some, []string{"structkeyexists"}, true},
		{"finds another name", some, []string{"structKeyExists", "b"}, false},
		{"records none", none, []string{"structKeyExists"}, false},
	} {
		if got := c.pr.RecordsCallsOf(c.names...); got != c.want {
			t.Errorf("%s: RecordsCallsOf(%v) = %v, want %v", c.name, c.names, got, c.want)
		}
	}

	if got := len(some.CallsWritten("structKeyExists")); got != 1 {
		t.Errorf("the parse asked for structKeyExists recorded %d calls of it, want 1", got)
	}
}

// CallsWrittenWithin is CallsWritten less the calls outside the range, in the
// same order, for a parse of every call and for one of the names alone.
func TestCallsWrittenWithinIsCallsWrittenInARange(t *testing.T) {
	src := `component {
	function a() { if (structKeyExists(x, "m")) { x.m(); } isNull(structKeyExists(y, "n")); }
	function b() { structKeyExists(z, "o"); ISNULL(z); other(); }
	structKeyExists(q, "p");
}`

	for name, opts := range map[string]*ParseOptions{
		"every call": {ExtractCalls: true},
		"named":      {FindCalls: []string{"structKeyExists", "isNull"}},
	} {
		pr := ParseWithOptions("file:///a.cfc", src, opts)
		all := pr.CallsWritten("structKeyExists", "isNull")

		if len(all) != 6 {
			t.Fatalf("%s: %d calls, want 6", name, len(all))
		}

		for from := 0; from <= len(src); from++ {
			for to := from; to <= len(src); to++ {
				var want []CallSite

				for i := range all {
					if int(all[i].StartByte) >= from && int(all[i].EndByte) <= to {
						want = append(want, all[i])
					}
				}

				got := pr.CallsWrittenWithin(from, to, "structKeyExists", "isNull")
				if !slices.EqualFunc(got, want, func(a, b CallSite) bool { return a.FuncName == b.FuncName && a.StartByte == b.StartByte }) {
					t.Fatalf("%s: %d..%d = %v, want %v", name, from, to, got, want)
				}
			}
		}

		if got := pr.CallsWrittenWithin(0, -1, "isNull"); got != nil {
			t.Errorf("%s: a range that ends before it starts holds %v", name, got)
		}
	}
}
