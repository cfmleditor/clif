package lint

import (
	"strings"

	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/parser"
)

// acfParserBuffer is the size of the character buffer Adobe ColdFusion's
// template parser reads source into. A closure the buffer splits can fail to
// compile (see checkClosureInTagCode); one that ends before the first refill
// cannot be split.
const acfParserBuffer = 4096

const closureInTagCodeMessage = "Closure in tag-based code. Adobe ColdFusion can fail to compile a closure " +
	"that crosses a 4096-character boundary in the file (\"Invalid construct: Either argument or name is missing\"), " +
	"so an edit anywhere above it can break the build. Pass a named function instead."

func init() {
	DefaultRegistry.Register(Rule{
		Code:            "CLOSURE_IN_TAG_CODE",
		DefaultSeverity: "WARNING",
		Check:           checkClosureInTagCode,
	})
}

// checkClosureInTagCode flags each anonymous `function (...) {...}` closure
// in a tag-based CFML file: in a tag's expression (`<cfset ArraySort(keys,
// function (a, b) {...}) />`) or in a <cfscript> block. clif's own rule;
// CFLint has none like it.
//
// Adobe ColdFusion 2025 (hf-14 checked, cfcompile and run time alike) fails
// to compile such a closure when its parser's 4096-character buffer refills
// inside it: "Invalid construct: Either argument or name is missing." when
// the refill falls in the parameter list, "Invalid CFML construct found on
// line N" when it falls in the `) />` after it, "Context validation error for
// the cfscript tag." when it falls in the `</cfscript>` after one. The code is
// valid: moving it by one character compiles. Where the refills fall depends
// on everything above the closure, so it cannot be predicted from the
// source, and an unrelated edit above it breaks or fixes the build.
//
// Not affected, so not reported: closures in a script component, arrow
// functions, JavaScript in the page, a closure whose tag or <cfscript> block
// ends before the first refill, and any closure in a project whose .clif.json
// sets cfmlEngine to lucee.
func checkClosureInTagCode(fc *FileContext) []report.Issue {
	if fc.CFMLEngine == "lucee" {
		return nil
	}

	src := fc.Text()
	if len(src) <= acfParserBuffer || parser.IsScriptSource(src) {
		return nil
	}

	var (
		out      []report.Issue
		openFrom = -1
	)

	for _, tag := range fc.Tags() {
		if tag.Name == "cfscript" {
			if !tag.Close {
				openFrom = tag.End
			} else if openFrom >= 0 {
				out = appendClosures(fc, out, src[openFrom:tag.Start], openFrom, tag.End)
				openFrom = -1
			}

			continue
		}

		if tag.Close {
			continue
		}

		text := tag.Text()
		name := 1 + len(tag.Name) // skip "<cfname"

		if name < len(text) {
			out = appendClosures(fc, out, text[name:], tag.Start+name, tag.End)
		}
	}

	return out
}

// appendClosures appends an issue for each anonymous closure in code, which
// starts at offset base in the file and belongs to a construct ending at end,
// unless that construct ends before the parser's first buffer refill.
func appendClosures(fc *FileContext, out []report.Issue, code string, base, end int) []report.Issue {
	if !strings.Contains(strings.ToLower(code), "function") {
		return out
	}

	if javaChars(fc.Text()[:min(end, len(fc.Text()))]) <= acfParserBuffer {
		return out
	}

	sc := parser.NewScriptScanner(code)
	prev := parser.Token{Kind: parser.TokEOF}

	for {
		tok := nextCode(sc)
		if tok.Kind == parser.TokEOF {
			return out
		}

		if tok.Kind == parser.TokIdent && strings.EqualFold(tok.Value, "function") &&
			prev.Kind != parser.TokDot && peekCode(sc).Kind == parser.TokLParen {
			out = append(out, fc.IssueAt(base+tok.Offset, closureInTagCodeMessage, ""))
		}

		prev = tok
	}
}

// nextCode is the scanner's next token that is not a comment or line break.
func nextCode(sc *parser.Scanner) parser.Token {
	for {
		tok := sc.NextSkipComments()
		if tok.Kind != parser.TokNewline {
			return tok
		}
	}
}

// peekCode is nextCode without moving the scanner.
func peekCode(sc *parser.Scanner) parser.Token {
	st := sc.Save()
	tok := nextCode(sc)
	sc.Restore(st)

	return tok
}

// javaChars counts s in UTF-16 code units, as Java (and so ColdFusion's
// parser) counts characters.
func javaChars(s string) int {
	n := 0

	for _, r := range s {
		n++
		if r >= 0x10000 {
			n++
		}
	}

	return n
}
