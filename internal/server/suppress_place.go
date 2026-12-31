package server

import (
	"strings"

	"github.com/cfmleditor/clif/internal/lint"
	"github.com/cfmleditor/clif/internal/parser"
)

// suppressHow is the kind of comment that silences a finding.
type suppressHow int

const (
	suppressNowhere     suppressHow = iota // no comment can stand near it
	suppressAtLineEnd                      // `// cflint ignore:` after the line's script
	suppressAboveScript                    // `// @CFLintIgnore` on a line above
	suppressAboveMarkup                    // `<!--- @CFLintIgnore --->` on a line above
)

// suppressPlacer finds where a suppression can be written without changing the
// code around it: a comment added to the end of a line that a string goes on
// past became part of the string, and one after a </cfscript> part of the page.
type suppressPlacer struct {
	path, content string

	lines   parser.LineTable
	regions []parser.Region
}

// at is the line, 0-based, that a suppression of a finding on line belongs to,
// and how it is written there.
func (p *suppressPlacer) at(line int) (int, suppressHow) {
	if p.lines == nil {
		p.lines = parser.NewLineTable(p.content)
		p.regions = withSQLIslands(lint.FileRegions(p.path, p.content), p.content)
	}

	start, ok := p.lines.Start(line)
	if !ok {
		return 0, suppressNowhere
	}

	text, _ := p.lines.Line(p.content, line)
	end := start + len(strings.TrimSuffix(text, "\r"))
	code := start + len(text) - len(strings.TrimLeft(text, " \t"))

	at := p.region(code)
	if at == nil || at.Kind != parser.RegionScript {
		// Script that starts on this line, after a <cfscript>, and goes on.
		if last := p.region(end); last != nil && last.Kind == parser.RegionScript && inTheOpen(last, end) {
			return line, suppressAtLineEnd
		}

		if at == nil {
			return line, suppressAboveMarkup
		}

		return p.aboveMarkup(line, code, at)
	}

	// Past an island's opening backticks the end of the line is its text.
	if last := p.region(end); last != nil && last.Island {
		return line, suppressAboveScript
	}

	if past := at.Offset + len(at.Text); (end < past || end == past && end == len(p.content)) && inTheOpen(at, end) {
		return line, suppressAtLineEnd
	}

	if inTheOpen(at, code) {
		return line, suppressAboveScript
	}

	return 0, suppressNowhere
}

// withSQLIslands is regions, those of content, and after them the SQL of each
// script `query { … }`, where only a CFML comment is not sent to the database.
func withSQLIslands(regions []parser.Region, content string) []parser.Region {
	out := regions

	for i := range regions {
		r := &regions[i]
		if r.Kind != parser.RegionScript {
			continue
		}

		for _, q := range parser.ScriptQueries(content[r.Offset : r.Offset+len(r.Text)]) {
			start, end := r.Offset+q.Start, r.Offset+q.End
			out = append(out, parser.Region{Kind: parser.RegionTag, Text: content[start:end], Offset: start, Island: true})
		}
	}

	return out
}

// region is the region holding offset, a tag island before the script around it.
func (p *suppressPlacer) region(offset int) *parser.Region {
	var found *parser.Region

	for i := range p.regions {
		r := &p.regions[i]
		if offset < r.Offset || offset > r.Offset+len(r.Text) || r.Kind == parser.RegionSkip {
			continue
		}

		if r.Kind == parser.RegionTag && r.Island {
			return r
		}

		// Where one region ends and the next begins, it is the next's.
		found = r
	}

	return found
}

// aboveMarkup is a comment above the line, or above the tag or the #...# the
// line is inside: a comment among a tag's attributes, in the struct a <cfset>
// holds or among the arguments of a call in the page does not compile. That tag
// must begin its line, for the comment to cover it.
func (p *suppressPlacer) aboveMarkup(line, code int, r *parser.Region) (int, suppressHow) {
	if open, _, ok := parser.OpenHashExpr(r.Text, 0, code-r.Offset); ok {
		line = p.lines.LineOf(r.Offset + open)
		code, _ = p.lines.Start(line)
	}

	for _, tag := range parser.CFTags(r.Text) {
		start, end := r.Offset+tag.Start, r.Offset+tag.End
		if start >= code {
			break
		}

		if code >= end {
			continue
		}

		line = p.lines.LineOf(start)

		from, _ := p.lines.Start(line)
		if strings.TrimLeft(p.content[from:start], " \t") != "" {
			return 0, suppressNowhere
		}

		break
	}

	return line, suppressAboveMarkup
}

// inTheOpen reports whether offset, in the script region r, is outside every
// string and comment. The end of a line that ends in a // comment is.
func inTheOpen(r *parser.Region, offset int) bool {
	at := offset - r.Offset
	for i := 0; i < at; {
		next := parser.SkipOpaque(r.Text, i)
		if next < 0 || next > at {
			return false
		}

		i = max(next, i+1)
	}

	return true
}
