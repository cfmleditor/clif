package server

import (
	"context"
	"encoding/json/v2"
	"slices"
	"strings"
	"time"

	sitter "github.com/tree-sitter/go-tree-sitter"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"

	"github.com/cfmleditor/clif/internal/conv"
	"github.com/cfmleditor/clif/internal/formatter"
	"github.com/cfmleditor/clif/internal/lex"
	cflog "github.com/cfmleditor/clif/internal/log"
	"github.com/cfmleditor/clif/internal/textdiff"
)

// handleRangeFormatting answers textDocument/rangeFormatting — the editor's
// "Format Selection".
//
// It formats the *whole* document and then returns only the edits that fall
// inside the requested lines. Formatting the selected text on its own would be
// the obvious approach and is the wrong one twice over: a selection rarely
// parses standalone (half a function, a tag whose close is outside it), and
// even when it does, its indentation depends on everything enclosing it. Going
// through the whole document instead makes the result identical, line for line,
// to what format-on-save would have produced — so formatting a selection can
// never disagree with formatting the file, and repeated selections converge
// rather than fight.
//
// The cost is that a document the grammar cannot parse is refused even when the
// selection itself is clean. That is the same refusal whole-document formatting
// makes, and for the same reason: the formatter has no rendering for an ERROR
// node.
func (s *Server) handleRangeFormatting(ctx context.Context, rawParams []byte) (any, error) {
	// Two gates, not one: formatting.enabled governs the formatter as a whole,
	// and features.rangeFormatting only this half of it. Without the second,
	// stopping a range-formatting defect means giving up format-on-save too.
	if !s.Formatting.Enabled || !s.Features.RangeFormatting {
		return nil, nil
	}

	var params protocol.DocumentRangeFormattingParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, err
	}

	return s.formatRanges(ctx, params.TextDocument.URI, []protocol.Range{params.Range}, params.Options)
}

// handleRangesFormatting answers textDocument/rangesFormatting (LSP 3.18):
// several ranges at once, as an editor sends for "Format Modified Lines". The
// document is formatted once, and an edit is kept when it lies entirely within
// one of the ranges, by the rule a single range follows.
func (s *Server) handleRangesFormatting(ctx context.Context, rawParams []byte) (any, error) {
	if !s.Formatting.Enabled || !s.Features.RangeFormatting {
		return nil, nil
	}

	var params protocol.DocumentRangesFormattingParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return nil, err
	}

	return s.formatRanges(ctx, params.TextDocument.URI, params.Ranges, params.Options)
}

// formatRanges formats the document once and answers the edits that fall
// inside ranges.
func (s *Server) formatRanges(ctx context.Context, docURI uri.URI, ranges []protocol.Range, options protocol.FormattingOptions) (any, error) {
	content, ok := s.getDocument(docURI)
	if !ok {
		return nil, nil
	}

	spans := make([]lineRange, 0, len(ranges))
	for _, r := range ranges {
		first, last := lineSpan(r)
		spans = append(spans, lineRange{first, last})
	}

	if len(spans) == 0 {
		return []protocol.TextEdit{}, nil
	}

	s.log.Info("formatting ranges", cflog.String("uri", string(docURI)), cflog.Int("ranges", len(spans)),
		cflog.Int("firstLine", spans[0].first), cflog.Int("lastLine", spans[len(spans)-1].last))

	// As handleFormatting: the text and settings are all it needs.
	cfg := s.Formatting

	releaseReadLoop(ctx)

	start := time.Now()

	var blocks []formatter.LineSpan

	formatted, err := formatParsed(content, options, &cfg, func(src []byte, tree *sitter.Tree) {
		blocks = formatter.MovedBlocks(src, tree)
	})
	elapsed := time.Since(start)

	if err != nil {
		// Deliberately quieter than the whole-document handler, which pops a
		// warning. "Format Selection" is often reached by keybinding while the
		// file is mid-edit and does not parse, and a modal-ish warning on every
		// keystroke-adjacent invocation is worse than doing nothing visible.
		s.log.Warn("range formatting failed", cflog.String("uri", string(docURI)), cflog.Duration("elapsed", elapsed), cflog.Err(err))

		return []protocol.TextEdit{}, nil
	}

	edits := rangesEdits(content, formatted, blocks, spans)
	s.log.Debug("range formatting complete",
		cflog.String("uri", string(docURI)),
		cflog.Int("edits", len(edits)),
		cflog.Duration("elapsed", elapsed))

	return s.withDocumentLineBreaks(docURI, edits), nil
}

// lineSpan converts a requested range into the inclusive line numbers it
// covers. Formatting is line-oriented — the formatter rebuilds whole lines — so
// a selection that starts or ends mid-line takes those lines whole, which is
// what the specification tells a server to do.
//
// The one subtlety is an end at character 0: selecting three whole lines in an
// editor produces an end position at the start of the *fourth*, and taking that
// line whole would reformat a line the user did not select.
func lineSpan(r protocol.Range) (first, last int) {
	first = int(r.Start.Line)
	last = int(r.End.Line)

	if r.End.Character == 0 && last > first {
		last--
	}

	return first, last
}

// lineRange is an inclusive span of lines a client asked to have formatted.
type lineRange struct{ first, last int }

// rangesEdits is rangeEdits for several spans: an edit is kept when it lies
// within any one of them. blocks are the lines the formatter moves together
// (formatter.MovedBlocks).
func rangesEdits(content, formatted string, blocks []formatter.LineSpan, spans []lineRange) []protocol.TextEdit {
	if formatted == content {
		return []protocol.TextEdit{}
	}

	src := strings.Split(content, "\n")
	dst := strings.Split(formatted, "\n")

	srcKeys := trimmedLines(src)
	dstKeys := trimmedLines(dst)

	var candidates []lineEdit

	// Structural changes first: lines the formatter added or removed. Between
	// two hunks the lines are key-equal and line up one to one, so the gaps are
	// walked in step and any raw difference there — the reindentation, the
	// requoting, the tag casing — becomes a single-line edit.
	srcPos, dstPos := 0, 0

	emitGap := func(srcEnd, dstEnd int) {
		for srcPos < srcEnd && dstPos < dstEnd {
			if src[srcPos] != dst[dstPos] {
				candidates = append(candidates, lineEdit{aStart: srcPos, aEnd: srcPos + 1, lines: dst[dstPos : dstPos+1]})
			}

			srcPos++
			dstPos++
		}
	}

	for _, h := range wholeHunks(textdiff.Hunks(srcKeys, dstKeys), srcKeys, dstKeys) {
		emitGap(h.AStart, h.BStart)
		candidates = append(candidates, lineEdit{aStart: h.AStart, aEnd: h.AEnd, lines: dst[h.BStart:h.BEnd]})
		srcPos, dstPos = h.AEnd, h.BEnd
	}

	emitGap(len(src), len(dst))

	return textEdits(coalesce(inRanges(wholeBlocks(candidates, blocks, src), spans, len(src))), len(src))
}

// wholeBlocks joins the edits that reach into one of blocks, and the lines
// between them, into one edit. Each line of a <script> was an edit of its own,
// so a selection that held some of them moved those alone, and the script came
// out ragged for good: the next format keeps how its lines stand to each other.
// Both lists are in source order.
func wholeBlocks(edits []lineEdit, blocks []formatter.LineSpan, src []string) []lineEdit {
	out := edits[:0:0]
	b := 0

	for i := 0; i < len(edits); {
		group := edits[i]
		i++

		for ; b < len(blocks); b++ {
			// Those of this block, or one an earlier block's edit runs into.
			for group.aStart <= blocks[b].Last && group.aEnd > blocks[b].First &&
				i < len(edits) && edits[i].aStart <= blocks[b].Last {
				// Copied once and then appended to, as coalesce does.
				if !group.owned {
					group.lines, group.owned = slices.Clone(group.lines), true
				}

				group.lines = append(append(group.lines, src[group.aEnd:edits[i].aStart]...), edits[i].lines...)
				group.aEnd = edits[i].aEnd
				i++
			}

			if blocks[b].Last >= group.aEnd {
				break
			}
		}

		out = append(out, group)
	}

	return out
}

// wholeHunks merges hunks until each one replaces code with the same code.
//
// The diff pairs lines by their text, and where lines repeat (a `timeout: 10,`
// in each of three structs, a `</cfif>`) it can pair one with another's. A line
// then goes in one hunk and comes back in the next, which is the same document
// when both are applied and lost or doubled code when a selection takes one.
// So a hunk is joined with those after it, and the lines between, until what
// they remove and what they write hold the same code.
func wholeHunks(hunks []textdiff.Hunk, src, dst []string) []textdiff.Hunk {
	out := hunks[:0:0]

	for i := 0; i < len(hunks); {
		group := hunks[i]

		var was, now codeText

		was.add(src[group.AStart:group.AEnd])
		now.add(dst[group.BStart:group.BEnd])

		for i++; i < len(hunks) && !was.same(&now); i++ {
			was.add(src[group.AEnd:hunks[i].AEnd])
			now.add(dst[group.BEnd:hunks[i].BEnd])

			group.AEnd, group.BEnd = hunks[i].AEnd, hunks[i].BEnd
		}

		out = append(out, group)
	}

	return out
}

// codeText is code as the formatter keeps it: without what it may add, take
// away or rewrite, which is whitespace, letter case, semicolons, quote marks, a
// tag's closing slash and a statement's braces. The braces are counted, so that
// one moved from a line to another is seen to be gone from the first.
type codeText struct {
	text  []byte // what same has not yet matched
	depth int
}

func (c *codeText) add(lines []string) {
	for _, line := range lines {
		for i := range len(line) {
			switch b := line[i]; b {
			case ' ', '\t', '\r', '\v', '\f', ';', '"', '\'', '/':
			case '{':
				c.depth++
			case '}':
				c.depth--
			default:
				c.text = append(c.text, lex.LowerASCII(b))
			}
		}
	}
}

// same reports whether c and o hold the same code, and drops what they have in
// common, so that asking again after adding to them reads only what is new.
func (c *codeText) same(o *codeText) bool {
	n := 0
	for n < len(c.text) && n < len(o.text) && c.text[n] == o.text[n] {
		n++
	}

	c.text, o.text = c.text[n:], o.text[n:]

	return len(c.text) == 0 && len(o.text) == 0 && c.depth == o.depth
}

// lineEdit replaces source lines [aStart,aEnd) with lines. An empty source
// range is an insertion before aStart.
//
// lines usually points into the formatted document rather than owning storage,
// which is what owned records: coalesce may not append to a borrowed slice,
// since doing so writes over the formatted lines that follow.
type lineEdit struct {
	aStart, aEnd int
	lines        []string
	owned        bool
}

// inRange keeps the edits that belong to the selected lines.
//
// An edit is kept only when it lies *entirely* within the selection. Overlap is
// not enough, because a formatter change is not always divisible: joining a
// five-line `<cfif ... >` header into one line is a single hunk covering all
// five, and there is no half of it to apply. Keeping such a hunk because it
// happens to reach into the selection would rewrite lines the user did not
// select — which is the one thing "Format Selection" must not do. Corpus
// measurement found 1,745 files where the overlap rule did exactly that.
//
// So the guarantee is: every change that fits inside the selection is applied,
// and a change straddling its edge is left alone. Widening the selection, or
// formatting the document, picks the straddling one up.
//
// An insertion modifies no existing line, so it only has to sit at a position
// inside the selection. The exception is the position one past the last line:
// that counts only at the end of the document, so a selection running to EOF
// still receives the trailing lines the formatter appends, with no special case
// for the whole-document request.
func inRange(candidates []lineEdit, first, last, nLines int) []lineEdit {
	kept := make([]lineEdit, 0, len(candidates))

	for _, c := range candidates {
		var keep bool
		if c.aStart == c.aEnd {
			keep = c.aStart >= first && (c.aStart <= last || (c.aStart == last+1 && c.aStart >= nLines))
		} else {
			keep = c.aStart >= first && c.aEnd <= last+1
		}

		if keep {
			kept = append(kept, c)
		}
	}

	return kept
}

// inRanges keeps the edits inRange would keep for any one of spans, in source
// order. An edit straddling two spans that do not meet is left alone, as one
// straddling the edge of a single span is.
func inRanges(candidates []lineEdit, spans []lineRange, nLines int) []lineEdit {
	if len(spans) == 1 {
		return inRange(candidates, spans[0].first, spans[0].last, nLines)
	}

	kept := make([]lineEdit, 0, len(candidates))

	for _, c := range candidates {
		for _, sp := range spans {
			if len(inRange([]lineEdit{c}, sp.first, sp.last, nLines)) == 1 {
				kept = append(kept, c)

				break
			}
		}
	}

	return kept
}

// coalesce merges edits that touch.
//
// Not cosmetic: the walk above naturally produces an insertion and a
// replacement at the same source position — a blank line added before a line
// that is also being reindented — and the protocol leaves the order of two
// edits sharing a position undefined, so a client may apply them either way
// round. Merging touching edits removes the ambiguity, and there is nothing
// between them to preserve.
func coalesce(edits []lineEdit) []lineEdit {
	merged := make([]lineEdit, 0, len(edits))

	for _, e := range edits {
		n := len(merged)
		if n == 0 || merged[n-1].aEnd != e.aStart {
			merged = append(merged, e)

			continue
		}

		prev := &merged[n-1]

		// Copy once, on the first merge into this edit, then append in place.
		// Re-copying per merge is the obvious spelling and is quadratic: a
		// whole-document format merges every changed line into one edit, so a
		// large file copied the whole accumulated slice thousands of times.
		// Measured on the corpus, that reached 13.9 GB and was killed.
		if !prev.owned {
			prev.lines = append(make([]string, 0, len(prev.lines)+len(e.lines)), prev.lines...)
			prev.owned = true
		}

		prev.lines = append(prev.lines, e.lines...)
		prev.aEnd = e.aEnd
	}

	return merged
}

// textEdits is edits to a document of nLines lines as the protocol writes them.
func textEdits(edits []lineEdit, nLines int) []protocol.TextEdit {
	out := make([]protocol.TextEdit, 0, len(edits))

	for _, e := range edits {
		text := ""
		if len(e.lines) > 0 {
			text = strings.Join(e.lines, "\n")

			// The document's last line has no line break for this to replace.
			if e.aEnd < nLines || e.aStart == e.aEnd {
				text += "\n"
			}
		}

		out = append(out, protocol.TextEdit{
			Range: protocol.Range{
				Start: protocol.Position{Line: conv.Uint32(e.aStart), Character: 0},
				End:   protocol.Position{Line: conv.Uint32(e.aEnd), Character: 0},
			},
			NewText: text,
		})
	}

	return out
}

func trimmedLines(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = strings.TrimSpace(l)
	}

	return out
}

// rangeFormattingProvider advertises range formatting, with several ranges at
// once (rangesSupport), when features.rangeFormatting is on; a client that
// predates rangesFormatting reads the options as plain range formatting.
func (s *Server) rangeFormattingProvider() protocol.DocumentRangeFormattingProvider {
	if !s.Features.RangeFormatting {
		return protocol.Boolean(false)
	}

	return &protocol.DocumentRangeFormattingOptions{RangesSupport: new(true)}
}
