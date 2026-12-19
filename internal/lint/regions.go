// Which parts of a file are CFScript and which are tags, and where each
// starts. Every rule asks here, so that all read a file the same way.

package lint

import (
	"path/filepath"
	"strings"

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

// regionsAt is the regions of text, a part of a file (a function's body) that
// starts at base, with each Offset counted from the start of the file.
func regionsAt(text string, base int) []parser.Region {
	regions := parser.ClassifyRegions(text)
	for i := range regions {
		regions[i].Offset += base
	}

	return regions
}

// Regions returns the classified tag/script regions of the file.
func (fc *FileContext) Regions() []parser.Region {
	fc.regionsOnce.Do(func() {
		fc.regions = classifyRegions(fc.Path, fc.Text())
	})

	return fc.regions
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

// blankComments is src with the CFML comments of its regions blanked and
// offsets kept. A script region's strings are read, so a "<!---"
// in one opens nothing and hides no code from a rule.
func blankComments(regions []parser.Region, src string) string {
	if !strings.Contains(src, "<!---") {
		return src
	}

	out := []byte(src)

	for _, r := range regions {
		var blanked string
		if r.Kind == parser.RegionScript {
			blanked = blankScriptComments(r.Text)
		} else {
			blanked = parser.BlankCFMLComments(r.Text)
		}

		for i := range len(blanked) {
			if blanked[i] != r.Text[i] {
				out[r.Offset+i] = blanked[i]
			}
		}
	}

	return string(out)
}

// blankScriptComments blanks the CFML comments of CFScript, stepping over its
// strings and its own comments.
func blankScriptComments(text string) string {
	out := []byte(text)

	for i := 0; i < len(text); {
		next := parser.SkipOpaque(text, i)
		if next <= i {
			i++ // neither, or a string left open

			continue
		}

		if text[i] == '<' {
			for k := i; k < next; k++ {
				if out[k] != '\n' && out[k] != '\r' {
					out[k] = ' '
				}
			}
		}

		i = next
	}

	return string(out)
}
