package lint

import (
	"math/rand/v2"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
)

// randomText joins n pieces drawn from pieces, so the words a scan looks for
// meet every separator and case around them.
func randomText(r *rand.Rand, pieces []string, n int) string {
	var b strings.Builder
	for range n {
		b.WriteString(pieces[r.IntN(len(pieces))])
	}

	return b.String()
}

// TestDirectScansMatchTheRegexpsTheyReplaced holds each hand-written lint
// scanner to the regular expression it replaced on ASCII inputs.
func TestDirectScansMatchTheRegexpsTheyReplaced(t *testing.T) {
	common := []string{" ", "  ", "\t", "\n", "\r\n", "\v", ".", ";", "{", "}", "(", ")", "[", "]", "\"", "'", "=", "#", "x", "X", "y1", "_", "$", "-", "*", "<", ">", "/", ":", "é"}

	cases := []struct {
		name    string
		findAll func(string) [][]int
		re      string
		pieces  []string
		samples []string
	}{
		{
			name:    "selfRequest",
			findAll: findSelfRequestRefs,
			re:      `(?i)\b(?:url|form)\s*(?:\.\s*([A-Za-z_]\w*)|\[\s*["']([A-Za-z_]\w*)["']\s*\])`,
			pieces:  []string{"url", "URL", "Url", "form", "FORM", "cfform", "urls", "ur", "orm", "k", "s", " url.a", " form . b", "(url['c']", " FORM[\"d\"]", " url.x.y", "[\""},
			samples: []string{
				`<cfset a = URL.x & form . y_2>`, `url["a"] form['b'] url[ "c" ]`, `myurl.x xform.y url.`, `url.url.x`,
				`form.x.y url.1 url._z`,
			},
		},
		{
			name:    "unscopedDefined",
			findAll: findUnscopedDefined,
			re:      `(?i)\b(?:isDefined|ParameterExists)\s*\(\s*["']?([A-Za-z_][\w.]*)["']?\s*\)`,
			pieces:  []string{"isDefined", "ISDEFINED", "isdefined", "ParameterExists", "parameterexists", "a.b", "x.y.z", "url.x", " isDefined(\"a\")", " isDefined(b.c)", " ParameterExists( 'd' )", "(", ")", "\""},
			samples: []string{
				`if (isDefined("x")) {}`, `<cfif IsDefined('url.x') and parameterExists(y)>`, `notisDefined("a") isDefined( "b.c" )`,
				`isDefined("x"isDefined("y")`,
			},
		},
		{
			name:    "unscopedParam",
			findAll: findUnscopedParams,
			re:      `(?i)(?:^|[;{}\s])param\s+(?:name\s*=\s*["']([A-Za-z_][\w.]*)["']|([A-Za-z_][\w.]*)\s*=)`,
			pieces:  []string{"param", "PARAM", "Param", "params", "cfparam", "name", "NAME", "a.b", "default", ";param x=", " param name=\"a\"", "{param  b.c =", "\nparam", " name=", "'z'"},
			samples: []string{
				`param name="x" default="1";`, `param x = 1;param y=2;`, `{param  NAME = 'a.b'}`, `xparam x=1`, `param x=param y=`,
				"param\tx\n=1", `param name="x"param name="y"`, `param name = 1`,
			},
		},
		{
			name:    "pageForm",
			findAll: findPageForms,
			re:      `(?is)<(?:form|cfform|[a-z]+:form)\b[^>]*\baction\s*=\s*["']([^"'?#]*?([\w\-]+\.cfm))[^"']*["'][^>]*>(.*?)(?:</form>|</cfform>|</[a-z]+:form>)`,
			pieces:  []string{"<form", "<FORM", "<cfform", "<x:form", "<ui:Form", "<formx", "<form1", "<forms", "</form>", "</cfform>", "</x:form>", " action=", "action", `"a.cfm"`, `'b/c-d.cfm?x=1'`, `"p.cfm#f"`, "<input name=a>", "<form:x", "<form action=\"a.cfm\">", "<x:form action='b/c.cfm?q'>", "</form>", "<cfform action=\"d.cfm#x\">", ">"},
			samples: []string{
				`<form action="save.cfm" method="post"><input name="a"></form>`,
				`<cfform name="f" action='dir/edit-page.cfm?x=1'><cfinput name="b"></cfform>`,
				`<ui:form action="a.cfm">x</ui:form><form action="b.cfm"></form>`,
				`<formx action="a.cfm"></form>`, `<x:form:y action="a.cfm"></form>`, `<FORM ACTION = "A.CFM"></FORM>`,
				`<form action="a.cfm"><form action="b.cfm"></form></form>`,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			re := regexp.MustCompile(tc.re)
			pieces := slices.Concat(common, tc.pieces)
			r := rand.New(rand.NewPCG(5, 6))

			check := func(s string) {
				t.Helper()

				if got, want := tc.findAll(s), re.FindAllStringSubmatchIndex(s, -1); !reflect.DeepEqual(got, want) {
					t.Fatalf("findAll(%q) = %v, want %v", s, got, want)
				}
			}

			for _, s := range tc.samples {
				check(s)
			}

			matched := 0

			for range 20000 {
				s := randomText(r, pieces, 1+r.IntN(24))
				check(s)

				if re.MatchString(s) {
					matched++
				}
			}

			if matched < 500 {
				t.Fatalf("only %d of the random texts matched; the test is not exercising the scan", matched)
			}
		})
	}

	t.Run("sqlSelectStar", func(t *testing.T) {
		re := regexp.MustCompile(`(?i)\bselect\s+(?:distinct\s+)?(?:top\s+\d+\s+)?\*`)
		pieces := slices.Concat(common, []string{"select", "SELECT", "Select", "distinct", "DISTINCT", "top", "TOP", "10", "0", "*", "a.*", " select *", " SELECT DISTINCT *", " select top 5 *", " select ", "* "})
		r := rand.New(rand.NewPCG(5, 6))

		check := func(s string) {
			t.Helper()

			want := -1
			if loc := re.FindStringIndex(s); loc != nil {
				want = loc[0]
			}

			if got := findSQLSelectStar(s); got != want {
				t.Fatalf("findSQLSelectStar(%q) = %d, want %d", s, got, want)
			}
		}

		for _, s := range []string{
			`SELECT * FROM t`, `select distinct * from t`, `SELECT TOP 10 * FROM t`, `select a.* from t`, `xselect * from`,
			`select  top  5  distinct *`, `select distinct top 3 *`,
		} {
			check(s)
		}

		matched := 0

		for range 20000 {
			s := randomText(r, pieces, 1+r.IntN(24))
			check(s)

			if re.MatchString(s) {
				matched++
			}
		}

		if matched < 500 {
			t.Fatalf("only %d of the random texts matched; the test is not exercising the scan", matched)
		}
	})
}

// oldSeededFromRequest is seededFromRequest as it was before requestSeeds.
func oldSeededFromRequest(src, name string, offset int) bool {
	if offset > len(src) {
		offset = len(src)
	}

	re := regexp.MustCompile(`(?i)(?:^|[^\w.])(?:variables\s*\.\s*)?` + regexp.QuoteMeta(name) + `\s*=\s*(?:url|form)\s*\.\s*` + regexp.QuoteMeta(name) + `\b`)

	return re.MatchString(parser.BlankCFMLComments(src[:offset]))
}

// TestRequestSeedsMatchSeededFromRequest holds requestSeeds to
// seededFromRequest at every offset of random pages, comments and cuts
// through them included.
func TestRequestSeedsMatchSeededFromRequest(t *testing.T) {
	pieces := []string{
		"x", "X", "xy", "y", "variables", "VARIABLES.", "variables .", " ", "\n", "=", " = ", ".", "url", "URL", "form", "Form",
		"url.x", "FORM.X", "form . x", "url.xy", " x = url.x", " variables.x=FORM.x", ";xy=url.xy", " y = form.y", "<!---", "--->", "<!--- c --->", "<!------->", "#", ";", "<cfset ", ">", "_", "a.",
	}
	r := rand.New(rand.NewPCG(7, 8))
	seededSome := 0

	for range 2500 {
		src := randomText(r, pieces, 1+r.IntN(20))
		seeds := newRequestSeeds(src)

		for _, name := range []string{"x", "xy", "y", "variables"} {
			for off := 0; off <= len(src)+1; off++ {
				got, want := seeds.seeded(name, off), oldSeededFromRequest(src, name, off)
				if got != want {
					t.Fatalf("seeded(%q, %d) in %q = %v, want %v", name, off, src, got, want)
				}

				if want {
					seededSome++
				}
			}
		}
	}

	if seededSome < 1000 {
		t.Fatalf("only %d offsets were seeded; the test is not exercising requestSeeds", seededSome)
	}
}
