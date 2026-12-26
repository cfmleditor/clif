package formatter

import (
	"strings"
	"testing"
)

func queryOpts(comma string) *Options {
	opts := testOpts()
	opts.QueryFormat = true
	opts.QueryCommaPosition = comma
	opts.WhitespaceOnly = true

	return &opts
}

// Whatever follows a `--` comment goes on the next line. Joined to it, a
// column or a condition became part of the comment, which no check of the
// text that is not whitespace can see.
func TestNothingIsJoinedToASQLLineComment(t *testing.T) {
	src := `<cfquery name="x">
	select a -- first
	, b /* two */
	-- on a line of its own
	, max( d, -- why
		e ) as f
	from t
	left join u -- outer
	on t.id = -- the id
		u.id
	where u.b > -- more than
		3
	and ( a = 1 -- one
		or a = 2 )
	and c in ( select id from z -- inner
		where q = 1 ) -- end
</cfquery>
`
	comments := []string{"first", "on a line of its own", "why", "outer", "the id", "more than", "one", "inner", "end"}

	for _, comma := range []string{"preserve", "before", "after"} {
		t.Run(comma, func(t *testing.T) {
			got := formatTwice(t, src, queryOpts(comma))

			for _, c := range comments {
				if !strings.Contains(got, "-- "+c+"\n") {
					t.Errorf("something follows the comment %q:\n%s", c, got)
				}
			}
		})
	}
}

// queryCommaPosition "after" lost or moved the commas after a cfqueryparam,
// so every such file was refused.
func TestTrailingQueryCommas(t *testing.T) {
	src := `<cfquery name="x">
	UPDATE t
	SET a = <cfqueryparam value="1" />
	, b = <cfqueryparam value="2" />,
	c = 3
	WHERE id = <cfqueryparam value="#id#" />
</cfquery>
`
	want := `<cfquery name="x">
	UPDATE t
	SET a = <cfqueryparam value="1" />,
	b = <cfqueryparam value="2" />,
	c = 3
	WHERE id = <cfqueryparam value="#id#" />
</cfquery>
`
	opts := queryOpts("after")
	opts.UseTabs = true

	if got := formatTwice(t, src, opts); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

// A comma that depends on a branch, or follows one, stays with it.
func TestAQueryCommaStaysInItsBranch(t *testing.T) {
	src := `<cfquery name="x">
	select a
	<cfif y>
		,b
	</cfif>
	,'c'
	<!--- note --->
	,d
	from t
</cfquery>
`
	fields := strings.Fields(formatTwice(t, src, queryOpts("after")))
	got := strings.Join(fields, " ")

	if want := "<cfif y> ,b </cfif> ,'c' <!--- note ---> ,d"; !strings.Contains(got, want) {
		t.Errorf("got %s, want it to contain %s", got, want)
	}
}

// A comment between a column and its value was dropped.
func TestQueryOperandCommentsAreKept(t *testing.T) {
	src := "<cfquery name=\"x\">\nselect a from t where t.b = <!--- why ---> 3 and t.c > <!--- also ---> 4\n</cfquery>\n"

	got := formatTwice(t, src, queryOpts(""))
	for _, c := range []string{"<!--- why --->", "<!--- also --->"} {
		if strings.Count(got, c) != 1 {
			t.Errorf("%s is not there once:\n%s", c, got)
		}
	}
}

// Whether parentheses fit on a line is judged from what is written. Every
// width near the limit has to give the same answer on the second format.
func TestQueryParenthesesAreStableAtTheWidth(t *testing.T) {
	for _, gap := range []string{"", " ", "   "} {
		src := "<cfquery name=\"x\">\nselect a from t where (" + gap + "a = 1 or (" + gap + "b = 2 and c in(1,2,3)" + gap + "))\n</cfquery>\n"

		for width := 20; width < 70; width++ {
			opts := queryOpts("")
			opts.QueryLineWidth = width
			formatTwice(t, src, opts)
		}
	}
}
