package formatter

import "testing"

// HTML character references ("&amp;", "&gt;", "&#123;", "&#x3C;") are their own
// `entity` nodes in the grammar. Left out of isInlineNode, they ended the inline
// text run around them, breaking the line at each `&` with no indent and
// dropping the following space (cfmleditor/cfmleditor#201).
func TestEntitiesInTextStayOnTheLine(t *testing.T) {
	const prose = "Something &amp; something else. UT &gt; Quake."

	for name, tc := range map[string]struct{ src, want string }{
		"issue 201 repro": {
			"<p>\n    " + prose + "\n</p>\n",
			"<p>\n    " + prose + "\n</p>\n",
		},
		"at the top of a document": {
			prose + "\n",
			prose + "\n",
		},
		"in cfoutput": {
			"<cfoutput>" + prose + "</cfoutput>\n",
			"<cfoutput>\n    " + prose + "\n</cfoutput>\n",
		},
		"single-line element": {
			"<p>" + prose + "</p>\n",
			"<p>" + prose + "</p>\n",
		},
		"in a cfif": {
			"<cfif show>\n    " + prose + "\n</cfif>\n",
			"<cfif show>\n\n    " + prose + "\n\n</cfif>\n",
		},
		"numeric and hex entities": {
			"<p>\n    A &#123; B &#x3C; C &nbsp; D\n</p>\n",
			"<p>\n    A &#123; B &#x3C; C &nbsp; D\n</p>\n",
		},
		"adjacent and spaced entities": {
			"<p>\n    &lt;&gt; &amp; &quot;\n</p>\n",
			"<p>\n    &lt;&gt; &amp; &quot;\n</p>\n",
		},
		"entity alone": {
			"<p>\n    &nbsp;\n</p>\n",
			"<p>\n    &nbsp;\n</p>\n",
		},
		"entity with hash expression": {
			"<cfoutput>\n    #a# &amp; #b#\n</cfoutput>\n",
			"<cfoutput>\n    #a# &amp; #b#\n</cfoutput>\n",
		},
		"hash expression and entity across newline preserves space": {
			"<option value=\"horizontal\">\n    #label#\n    &ndash; Horizontal\n</option>\n",
			"<option value=\"horizontal\">\n    #label# &ndash; Horizontal\n</option>\n",
		},
		"long hash expression and entity wraps idempotently": {
			"<select>\n    <option value=\"horizontal\">\n        #esapiEncode('html',application.rbFactory.getKeyValue(session.rb,'sitemanager.flipimage.very.long.key.name'))# &ndash; Horizontal\n    </option>\n</select>\n",
			"<select>\n    <option value=\"horizontal\">\n        #esapiEncode('html',application.rbFactory.getKeyValue(session.rb,'sitemanager.flipimage.very.long.key.name'))#\n        &ndash; Horizontal\n    </option>\n</select>\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := formatStable(t, tc.src); got != tc.want {
				t.Errorf("got:\n%q\nwant:\n%q", got, tc.want)
			}
		})
	}
}
