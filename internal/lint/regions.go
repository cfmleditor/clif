// Which parts of a file are CFScript and which are tags, and where each
// starts. Every rule asks here, so that all read a file the same way.

package lint

import (
	"bytes"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

// classifyRegions is parser.ClassifyRegions for the file at path, whose
// extension settles what its content alone does not: a .cfs file is script
// throughout, and a .cfm template is markup even when it holds no CF tag (an
// HTML partial), unless it says otherwise with a <cfscript> or a script
// component header.
func classifyRegions(path, src string) []parser.Region {
	ext := filepath.Ext(path)
	if ext == "" {
		ext = ".cfm" // an unnamed text is read as a template
	}

	if strings.EqualFold(ext, ".cfs") {
		return []parser.Region{{Kind: parser.RegionScript, Text: src}}
	}

	regions := parser.ClassifyRegions(src)
	if strings.EqualFold(ext, ".cfm") && len(regions) == 1 && regions[0].Kind == parser.RegionScript &&
		parser.IndexFold(src, "<cfscript") < 0 && !startsWithScriptComponent(src) {
		regions[0].Kind = parser.RegionTag
	}

	return regions
}

// FileRegions is the regions of the file at path as every rule reads them, for
// a caller that edits it: where a line is markup, a suppression is a CFML
// comment.
func FileRegions(path, src string) []parser.Region {
	return classifyRegions(path, src)
}

// regionsAt is the regions of text, a part of a file (a function's body) that
// starts at base, with each Offset counted from the start of the file.
func regionsAt(text string, base int) []parser.Region {
	regions := parser.ClassifyRegions(text)
	for i := range regions {
		regions[i].Offset += base

		if regions[i].Kind == parser.RegionScript {
			regions[i].Text = parser.ScriptCode(regions[i].Text)
		}
	}

	return regions
}

// bodyCode is the code in a function's body.
type bodyCode struct {
	regions []parser.Region // offsets counted from the base codeOf was given
	// tags is the body as a scanner for tags reads it: a tag function's whole,
	// and only the tag islands of a script one, the rest blanked.
	tags string
}

// codeOf is the code in body, the body of sp, which starts at base. A script
// function's is script but for its tag islands and SQL (```…```), whose words
// are no variables.
func codeOf(sp *parser.FunctionSpan, body string, base int) bodyCode {
	if sp.Params < 0 {
		return bodyCode{regions: regionsAt(body, base), tags: body}
	}

	if !strings.Contains(body, "```") {
		return bodyCode{regions: []parser.Region{{Kind: parser.RegionScript, Text: body, Offset: base}}}
	}

	code := bodyCode{regions: parser.ScriptRegions(body)}

	if len(code.regions) > 1 {
		tags := bytes.Repeat([]byte{' '}, len(body))
		for _, r := range code.regions[1:] {
			copy(tags[r.Offset:], r.Text)
		}

		code.tags = string(tags)
	}

	for i := range code.regions {
		code.regions[i].Offset += base
	}

	return code
}

// Regions returns the classified tag/script regions of the file, the SQL of a
// script `query { … }` blanked.
func (fc *FileContext) Regions() []parser.Region {
	fc.splitRegions()

	return fc.regions
}

// scriptQueries are the file's script `query { … }` statements, their offsets
// counted from its start.
func (fc *FileContext) scriptQueries() []parser.ScriptQuery {
	fc.splitRegions()

	return fc.queries
}

// queriesQueries reports whether text, the attributes of a query or code that
// runs one, asks for a query of queries: `dbtype="query"`, `{ dbtype: "query" }`,
// `setDBType( "query" )`.
func queriesQueries(text string) bool {
	for pos := 0; ; {
		at := parser.IndexFold(text[pos:], "dbtype")
		if at < 0 {
			return false
		}

		pos += at + len("dbtype")

		value := strings.TrimLeft(text[pos:], " \t\r\n=:(\"'")
		if lex.HasPrefixFold(value, "query") && (len(value) == len("query") || !lex.IsWord(value[len("query")])) {
			return true
		}
	}
}

func (fc *FileContext) splitRegions() {
	fc.regionsOnce.Do(func() {
		fc.regions = classifyRegions(fc.Path, fc.Text())

		for i := range fc.regions {
			r := &fc.regions[i]
			if r.Kind != parser.RegionScript {
				continue
			}

			for _, q := range parser.ScriptQueries(r.Text) {
				q.Start += r.Offset
				q.End += r.Offset
				fc.queries = append(fc.queries, q)
			}

			r.Text = parser.ScriptCode(r.Text)
		}
	})
}

// IsScript reports whether the file is CFScript as a whole: one script region
// over all of it, any tag islands lying within.
func (fc *FileContext) IsScript() bool {
	regions := fc.Regions()

	return len(regions) > 0 && regions[0].Kind == parser.RegionScript &&
		regions[0].Offset == 0 && len(regions[0].Text) == len(fc.Content)
}

func startsWithScriptComponent(src string) bool {
	sc := parser.NewSourceScanner(src)
	tok := sc.NextSkipComments()

	return tok.Kind == parser.TokIdent && (strings.EqualFold(tok.Value, "component") || strings.EqualFold(tok.Value, "interface"))
}

// blankComments is src with its CFML comments blanked, offsets kept. They are
// found over the whole text, so one runs to its own close past anything that
// ends a region; only in a script region is a "<!---" inside a string or a
// script comment not one, so that it hides no code from a rule.
func blankComments(regions []parser.Region, src string) string {
	return blankCFML(regions, src, 0)
}

// blankCFML is blankComments, leaving up to strays openers that never close as
// they are and reading on past them.
func blankCFML(regions []parser.Region, src string, strays int) string {
	at := strings.Index(src, "<!---")
	if at < 0 {
		return src
	}

	kept := scriptOpaqueSpans(regions, false)
	out := []byte(src)

	for next := 0; at >= 0; {
		for next < len(kept) && kept[next][1] <= at {
			next++
		}

		var end int
		if next < len(kept) && kept[next][0] <= at {
			end = kept[next][1]
		} else {
			var closed bool

			end, closed = parser.CFMLCommentEnd(src, at)
			if !closed && strays > 0 {
				strays--
				end = at + len("<!---")
			} else {
				for k := at; k < end; k++ {
					if out[k] != '\n' && out[k] != '\r' {
						out[k] = ' '
					}
				}
			}
		}

		rel := strings.Index(src[end:], "<!---")
		if rel < 0 {
			break
		}

		at = end + rel
	}

	return string(out)
}

// scriptOpaqueSpans is where the strings and script comments of the script
// regions lie, and with cfml their CFML comments too, in file offsets and in
// order.
func scriptOpaqueSpans(regions []parser.Region, cfml bool) [][2]int {
	var spans [][2]int

	for _, r := range regions {
		if r.Kind != parser.RegionScript {
			continue
		}

		for i := 0; i < len(r.Text); {
			next := parser.SkipOpaque(r.Text, i)
			if next <= i {
				i++ // neither, or a string left open

				continue
			}

			if cfml || r.Text[i] != '<' {
				spans = append(spans, [2]int{r.Offset + i, r.Offset + next})
			}

			i = next
		}
	}

	slices.SortFunc(spans, func(a, b [2]int) int { return a[0] - b[0] })

	return spans
}
