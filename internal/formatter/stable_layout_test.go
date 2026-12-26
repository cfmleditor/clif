package formatter

import (
	"strings"
	"testing"
)

// formatTwice formats src and then the result, and fails if the second format
// changes anything.
func formatTwice(t *testing.T, src string, opts *Options) string {
	t.Helper()

	run := func(src string) string {
		out, err := Format([]byte(src), parse(t, src), opts)
		if err != nil {
			t.Fatalf("format: %v\n%s", err, src)
		}

		return string(out)
	}

	once := run(src)
	if twice := run(once); twice != once {
		t.Errorf("a second format changed the file\nfirst:\n%s\nsecond:\n%s", once, twice)
	}

	return once
}

// A template that holds only text is not laid out: its lines were joined into
// paragraphs, which for a robots.txt or an INI file is a different file.
func TestPlainTextIsLeftAlone(t *testing.T) {
	for name, src := range map[string]string{
		"ini":        "; settings\n[main]\nname=one\nlonger name = two words\n\n\n[other]\na=1\n",
		"robots":     "User-agent: *\nDisallow: /admin\n   Disallow: /private\n",
		"json":       "{\n  \"a\": \"one,\n two\",\n  \"b\": [1,\n2]\n}\n",
		"css":        "body { color: red }\n.a,\n.b { margin: 0 }\n",
		"no newline": "one\ntwo",
		"windows":    "[main]\r\nname=one\r\nother=two\r\n",
		"mark":       "\uFEFF[main]\nname=one\nother=two\n",
	} {
		t.Run(name, func(t *testing.T) {
			opts := testOpts()
			if got := formatTwice(t, src, &opts); got != src {
				t.Errorf("got %q, want %q", got, src)
			}
		})
	}
}

// Markup is still laid out, and so is a component.
func TestMarkupIsStillFormatted(t *testing.T) {
	for _, src := range []string{
		"text\n<cfif a>\n<cfset b = 1>\n</cfif>\n",
		"component {\nfunction a() {\nreturn 1;\n}\n}\n",
	} {
		opts := testOpts()
		if got := formatTwice(t, src, &opts); got == src {
			t.Errorf("left as written:\n%s", got)
		}
	}
}

// The grammar can take a tag's body for a block of its own after a call. No
// semicolon goes between them: it would end the loop before its body.
func TestATagKeepsItsBody(t *testing.T) {
	// The statement before is what makes the grammar do it here.
	loop := "foo( a = \"b\" );\ncfloop( from = 1, to = 5, index = \"i\" )\n{\n}\n"

	bodies := map[string]string{
		"loop":    loop + loop,
		"comment": "foo( a = \"b\" );\ncfloop( from = 1, to = 5 ) // each row\n{\nfoo( i );\n}\nfoo();\n",
		"semi":    "cfquery( name = form.q result = \"r\" )\n{\necho( 1 );\n};\nfoo();\n",
		"case":    "switch( a ) {\ncase 1:\n" + loop + "break;\ndefault:\n" + loop + "}\n",
	}
	wraps := map[string]string{
		"function": "component {\nfunction a() {\n%}\n}\n",
		"cfscript": "<cfscript>\n%</cfscript>\n",
	}

	for name, body := range bodies {
		for in, wrap := range wraps {
			for _, brace := range []string{"same-line", "next-line"} {
				t.Run(name+" "+in+" "+brace, func(t *testing.T) {
					opts := testOpts()
					opts.BraceStyle = brace

					got := formatTwice(t, strings.Replace(wrap, "%", body, 1), &opts)
					for line := range strings.Lines(got) {
						if line = strings.TrimSpace(line); strings.HasPrefix(line, "cf") && strings.HasSuffix(line, ";") {
							t.Errorf("%q was cut from its body:\n%s", line, got)
						}
					}
				})
			}
		}
	}

	opts := testOpts()
	opts.BraceStyle = "next-line"

	got := formatTwice(t, "component( output = false, settings = '{ a = [\"b\"] }' ) {\nfunction a() {\nreturn 1;\n}\n}\n", &opts)
	if strings.Contains(got, ");") {
		t.Errorf("the component was cut from its body:\n%s", got)
	}
}

// Arguments split for width keep the separators they were written with.
func TestSplittingArgumentsAddsNoCommas(t *testing.T) {
	opts := testOpts()
	opts.LineWidth = 60
	opts.WhitespaceOnly = true

	for _, call := range []string{
		`cfdirectory(directory="#dir.something.longer.still#" action="create");`,
		`cflog(file="#logname.something.longer#" text="load test", type="error");`,
		`callOne("something fairly long here", "and something more",);`,
	} {
		src := "component {\n\tfunction a() {\n\t\t" + call + "\n\t}\n}\n"

		got := formatTwice(t, src, &opts)
		if strings.Count(got, ",") != strings.Count(src, ",") {
			t.Errorf("commas changed:\n%s", got)
		}
	}
}

// A comment after a statement goes on its own line, with the blank line that
// follows a statement of several already there on the first format.
func TestCommentAfterASplitStatementIsStable(t *testing.T) {
	opts := testOpts()
	opts.LineWidth = 40

	for _, stmt := range []string{
		"t.string(names = 'one, two, three, four', limit = 255) // note",
		"var a = t.string(names = 'one, two, three, four', limit = 255) // note",
		"return t.string(names = 'one, two, three, four', limit = 255) /* note */;",
	} {
		formatTwice(t, "component {\nfunction a() {\n"+stmt+"\nb = 1\n}\n}\n", &opts)
	}
}

// A formatted file ends in one line break, also one that closes what another
// template opened.
func TestAFileEndsInOneLineBreak(t *testing.T) {
	for _, src := range []string{
		"<p>a</p>\n</body>\n</html>\n",
		"<p>a</p>\n</div>",
		"<cfset a = 1>\n</form>\n\n\n",
		"<cfset a = 1>\nsome text\n",
	} {
		opts := testOpts()

		got := formatTwice(t, src, &opts)
		if !strings.HasSuffix(got, "\n") || strings.HasSuffix(got, "\n\n") {
			t.Errorf("%q formats to %q", src, got)
		}
	}
}

// The closing tags of a footer, whose opening ones are in another template,
// keep their lines. They were joined into one.
func TestAFootersClosingTagsKeepTheirLines(t *testing.T) {
	src := "\t\t</div>\n\t</div>\n<cfset a = 1>\n<cfif b>\n</div>\n</section>\n</cfif>\n<cfif c>\n</p></cfif>\n</body>\n</html>\n"
	opts := testOpts()

	got := formatTwice(t, src, &opts)

	tags := []string{}

	for line := range strings.Lines(got) {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "</") {
			tags = append(tags, line)
		}
	}

	want := "</div> </div> </div> </section> </cfif> </p> </cfif> </body> </html>"
	if strings.Join(tags, " ") != want {
		t.Errorf("got %q, want %q in\n%s", tags, want, got)
	}
}
