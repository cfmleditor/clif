package lint

import (
	"strconv"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/lint/report"
)

// maxControlsPerLine is how many stray control characters one line reports
// before the rest are only counted: a line of binary pasted into a page would
// otherwise report each of its bytes.
const maxControlsPerLine = 3

func init() {
	DefaultRegistry.Register(Rule{
		Code:            "INVALID_SOURCE_CHARACTER",
		DefaultSeverity: "ERROR",
		Check:           checkInvalidSourceCharacter,
	})
}

// checkInvalidSourceCharacter flags each NUL byte, and each other C0 control
// character but tab, line feed, form feed and carriage return
// (lex.IsStrayControl), in a CFML file: an editor that writes the character
// itself where the code meant its escape. The grammar then stops parsing,
// reporting the error at the enclosing element (a <script> a thousand lines
// up), and file and git call the page binary. clif's own rule; CFLint has
// none like it.
//
// One finding per character, at most maxControlsPerLine on a line; the last
// of those says how many more the line holds.
func checkInvalidSourceCharacter(fc *FileContext) []report.Issue {
	src := fc.Content

	at := lex.StrayControl(src)
	if at < 0 {
		return nil
	}

	var (
		out    []report.Issue
		line   = -1
		onLine int
		extra  int
	)

	flushExtra := func() {
		if extra > 0 {
			last := &out[len(out)-1]
			suffix := " (" + strconv.Itoa(extra) + " more on this line not reported)"
			last.Message += suffix
			last.Locations[0].Message += suffix
		}

		extra = 0
	}

	for i := at; i < len(src); i++ {
		c := src[i]
		if !lex.IsStrayControl(c) {
			continue
		}

		l, _ := fc.Pos1(i)
		if l != line {
			flushExtra()

			line, onLine = l, 0
		}

		onLine++
		if onLine > maxControlsPerLine {
			extra++

			continue
		}

		msg := capitalise(lex.ControlName(c)) + " in source; write it as an escape (" + lex.ControlEscapes(c) + ")."
		out = append(out, fc.IssueAt(i, msg, ""))
	}

	flushExtra()

	return out
}

func capitalise(s string) string {
	if s != "" && s[0] >= 'a' && s[0] <= 'z' {
		return string(s[0]-'a'+'A') + s[1:]
	}

	return s
}
