// Package parser provides a hand-written recursive descent parser for CFML
// and CFScript that extracts function definitions, variable declarations, and
// component references.
package parser

import (
	"slices"
	"strings"
	"sync"
)

// TokenKind classifies a lexical token.
type TokenKind uint8

// TokenKind values produced by the scanner.
const (
	TokEOF TokenKind = iota
	TokIdent
	TokString       // "..." or '...'
	TokNumber       // 123, 1.5
	TokLParen       // (
	TokRParen       // )
	TokLBrace       // {
	TokRBrace       // }
	TokLBracket     // [
	TokRBracket     // ]
	TokDot          // .
	TokComma        // ,
	TokSemicolon    // ;
	TokEquals       // =
	TokLT           // <
	TokGT           // >
	TokSlash        // /
	TokHash         // #
	TokColon        // :
	TokQuestion     // ?
	TokBang         // !
	TokAmpersand    // &
	TokPipe         // |
	TokPlus         // +
	TokMinus        // -
	TokStar         // *
	TokPercent      // %
	TokCaret        // ^
	TokAt           // @
	TokNewline      // \n (tracked for line counting)
	TokCFComment    // <!--- ... --->
	TokBlockComment // /* ... */
	TokLineComment  // // ...
	TokOther        // anything else
	TokDoubleColon  // :: (static member access)
)

// Token is a lexical token with position info.
type Token struct {
	Value  string
	Offset int // byte offset in source
	// Line is the 0-based line number. An int32 beside Kind: a source is at
	// most vfs.MaxFileSize bytes, and the two share one word.
	Line int32
	Kind TokenKind
}

// Scanner tokenizes CFML/CFScript source.
type Scanner struct {
	src              string
	pos              int
	LastBlockComment string // most recent /** ... */ or /* ... */ comment value

	// One token of lookahead, filled by PeekSkipComments and consumed by
	// NextSkipComments. The parsers reach the scanner through those two and
	// nothing else, and they overwhelmingly peek at a token and then take it:
	// 105 peek sites against 165 next sites, most of them paired. Without this
	// the pair tokenises the same bytes twice and skips the same comments and
	// newlines twice, which made the two of them 57% of a parse.
	//
	// peekComment records what the peeked scan did to LastBlockComment rather
	// than just its value, because a peek's effect on that field has always
	// outlived the peek — PeekSkipComments restores pos and line and leaves
	// LastBlockComment set — and parseFunction reads and clears the field
	// between a peek and the matching next. Replaying the assignment only when
	// the scan actually made one keeps both orderings answering as before: a
	// scan that crossed a block comment re-sets the field over the clear, and
	// one that crossed none leaves whatever the clear left.
	peekTok     Token
	peekPos     int
	peekComment string
	// line and peekLine are int32 side by side, which is what leaves room in
	// 120 bytes for aux; a file of two billion lines is not parsed.
	line     int32
	peekLine int32

	peeked         bool
	peekSetComment bool

	// interpStrings makes a `#` inside a string open an expression, in which a
	// string may be opened with the same quote character. Off by default and
	// turned on only where the text is known to be CFScript — see scanString.
	interpStrings bool
	commentSeq    uint32

	// aux holds what only some scanners need, behind one pointer so the
	// scanner stays within 120 bytes: a replaying scanner's tokens, or a tag
	// file's script regions. A pointer, so a copied cursor shares them.
	aux *scannerAux
}

// scannerAux is a Scanner's rarely set state.
type scannerAux struct {
	// replay, when set, is src already tokenised (tokenize): NextSkipComments
	// and PeekSkipComments read it instead of scanning, at the index peekPos
	// holds (a replaying scanner never peeks), and pos is the offset of the
	// token there. The passes after a parse walk a region's tokens several
	// times over, and restore to a token's offset for every identifier;
	// replaying makes each of those an index rather than a scan.
	replay *[]Token
	// scriptSpans are the [start, end) offsets of the text's script regions:
	// a string inside one reads as interpStrings reads it, one outside as
	// plain. NewSourceScanner sets them for a tag file.
	scriptSpans [][2]int
	// refs, set on a parse's scanner of a script region, records the file
	// references in the tokens the walk reads (file_refs.go): each one is
	// handed over as it is first produced, past any comment.
	refs *scriptRefs
}

// watch has s hand each token it produces to w (nil to stop).
func (s *Scanner) watch(w *scriptRefs) {
	if s.aux == nil {
		if w == nil {
			return
		}

		s.aux = &scannerAux{}
	}

	s.aux.refs = w
}

// replayTokens is the tokens a replaying scanner reads, or nil.
func (s *Scanner) replayTokens() *[]Token {
	if s.aux == nil {
		return nil
	}

	return s.aux.replay
}

// NewScriptScanner is a scanner for text known to be CFScript: a string reads
// as the parse reads it, a `#...#` inside it opening an expression in which
// the same quote may open another string. A plain scanner ends
// "{#listLast( p, "{" )#)" at the second quote and takes the `{` after it for
// a brace, which threw every function finder that counted braces off for the
// rest of the file.
func NewScriptScanner(src string) *Scanner {
	sc := NewScanner(src)
	sc.interpStrings = true

	return sc
}

// NewSourceScanner is a scanner for text of any kind, read with the string
// rule its kind needs: NewScriptScanner's where the text is CFScript as a
// whole (IsScriptSource), a plain scanner's where it holds CF tags, whose
// markup strings a `#` does not open. Every walk over a file, a function body
// or an expression whose kind its caller does not know starts here, so none
// reads CFScript's strings by the tag rule: a plain scanner lost every
// function after ColdBox Router.cfc's "{#listLast( p, "{" )#)".
//
// In a file that mixes the two, each string reads by the rule of the region
// it is in, as ClassifyRegions splits the file: a <cfscript> block's by
// CFScript's, the markup around it by the plain one.
func NewSourceScanner(src string) *Scanner {
	return newSourceScanner(src, isScriptFile(src))
}

// newSourceScanner is NewSourceScanner for a text whose isScriptFile is known.
func newSourceScanner(src string, script bool) *Scanner {
	sc := NewScanner(src)
	if script {
		sc.interpStrings = true

		return sc
	}

	if IndexFold(src, "<cfscript") < 0 {
		return sc
	}

	var spans [][2]int

	regions, _ := splitCFScriptBlocks(src)
	for _, r := range regions {
		if r.Kind == RegionScript {
			spans = append(spans, [2]int{r.Offset, r.Offset + len(r.Text)})
		}
	}

	if spans != nil {
		sc.aux = &scannerAux{scriptSpans: spans}
	}

	return sc
}

// interpAt reports whether a string starting at pos reads by CFScript's rule.
func (s *Scanner) interpAt(pos int) bool {
	if s.interpStrings || s.aux == nil {
		return s.interpStrings
	}

	spans := s.aux.scriptSpans

	i, _ := slices.BinarySearchFunc(spans, pos, func(sp [2]int, p int) int {
		switch {
		case sp[1] <= p:
			return -1
		case sp[0] > p:
			return 1
		default:
			return 0
		}
	})

	return i < len(spans) && spans[i][0] <= pos && pos < spans[i][1]
}

// OpenGroups is how many parentheses, braces and brackets src, CFScript or a
// CF expression, leaves open: each kind's opens less its closes, counted
// where NewScriptScanner reads them, so none in a string, in a quoted
// argument inside a string's #...#, or in a comment counts. The resolver asks
// it of an assignment's line to know whether the statement runs on, where a
// byte count joined `x = f( ")" )`'s next line and took
// `x = "#g( "(" )#"` for unbalanced. Its scanner stays on the stack: it is
// asked once per line an assignment lookup reads.
func OpenGroups(src string) (parens, braces, brackets int) {
	var sc Scanner

	sc.reset(src)
	sc.interpStrings = true

	for {
		switch sc.NextSkipComments().Kind {
		case TokEOF:
			return parens, braces, brackets
		case TokLParen:
			parens++
		case TokRParen:
			parens--
		case TokLBrace:
			braces++
		case TokRBrace:
			braces--
		case TokLBracket:
			brackets++
		case TokRBracket:
			brackets--
		default:
		}
	}
}

// IsScriptSource reports whether content is CFScript as a whole, as
// ClassifyRegions decides: a script component, or text with no CF tag. Only
// such text should be read with NewScriptScanner.
func IsScriptSource(content string) bool { return isScriptFile(content) }

// tokenize is every token of src that a CFScript scanner's NextSkipComments
// returns (interpolated strings included), ending in TokEOF.
func tokenize(src string) []Token {
	// About one token per six bytes of CFScript, as resolve's tokenize sizes
	// it: grown from nil, the list is copied through every doubling.
	return tokenizeInto(make([]Token, 0, len(src)/6), src)
}

// tokenizeInto is tokenize appending to toks[:0], whose array it reuses.
func tokenizeInto(toks []Token, src string) []Token {
	sc := NewScanner(src)
	sc.interpStrings = true
	toks = toks[:0]

	for {
		t := sc.NextSkipComments()
		toks = append(toks, t)

		if t.Kind == TokEOF {
			return toks
		}
	}
}

// tokenPool holds the token lists the passes after a parse share
// (ParseResult.scriptTokens), reused across parses: a region's tokens are
// 40 bytes each, and allocating them per parse cost more in collection than
// replaying them saved.
var tokenPool = sync.Pool{New: func() any { return new([]Token) }}

// newReplayScanner reads toks, tokenize's answer for src, as a scanner would
// read src. Only NextSkipComments, PeekSkipComments, Save and Restore move
// it; LastBlockComment is not kept.
func newReplayScanner(src string, toks *[]Token) *Scanner {
	return &Scanner{src: src, aux: &scannerAux{replay: toks}, pos: (*toks)[0].Offset, line: (*toks)[0].Line}
}

// replayAt moves to the token at index i.
func (s *Scanner) replayAt(i int) {
	t := &(*s.aux.replay)[i]
	s.peekPos, s.pos, s.line = i, t.Offset, t.Line
}

// replayNext takes the token at the replay index.
func (s *Scanner) replayNext() Token {
	toks := *s.aux.replay
	t := toks[s.peekPos]

	if s.peekPos < len(toks)-1 {
		s.replayAt(s.peekPos + 1)
	}

	return t
}

// replaySeek moves to the first token at or after offset pos.
func (s *Scanner) replaySeek(pos int) {
	toks := *s.aux.replay

	// The passes restore to the token they just read, or the one in front.
	switch i := s.peekPos; {
	case toks[i].Offset == pos:
		return
	case i > 0 && toks[i-1].Offset == pos:
		s.replayAt(i - 1)

		return
	}

	i, _ := slices.BinarySearchFunc(toks, pos, func(t Token, pos int) int { return t.Offset - pos })
	s.replayAt(min(i, len(toks)-1))
}

// reset makes s the scanner NewScanner(src) returns, whatever it was before.
func (s *Scanner) reset(src string) {
	*s = Scanner{src: src}
	if strings.HasPrefix(src, bomUTF8) {
		s.pos = len(bomUTF8)
	}
}

// NewScanner creates a scanner for the given source.
func NewScanner(src string) *Scanner {
	// A UTF-8 BOM is an encoding marker, not a token. It is invisible in an
	// editor and 561 of the 5,629 corpus files carry one, so a scanner that
	// stops at it answers "the first token is not `component`" — which is what
	// ClassifyRegions asks to decide whether a `.cfc` is script or tag syntax.
	// Such a file then went to the tag splitter, and one that mentions
	// `<script>` inside a string literal came apart into regions parsed from
	// the middle of an expression: 800 lines of ColdBox's HTMLHelperSpec with
	// no function and almost no call found.
	sc := &Scanner{}
	sc.reset(src)

	return sc
}

// bomUTF8 is the UTF-8 byte order mark.
const bomUTF8 = "\xef\xbb\xbf"

// Pos returns the current byte offset.
func (s *Scanner) Pos() int { return s.pos }

// Line returns the current line number.
func (s *Scanner) Line() int { return int(s.line) }

// ScannerState holds saved scanner position for backtracking.
type ScannerState struct {
	pos  int
	line int
}

// Save returns the current scanner state for later restoration. A pending
// lookahead needs no saving: PeekSkipComments leaves pos and line where they
// were, so the state recorded here is the one in front of the peeked token.
func (s *Scanner) Save() ScannerState { return ScannerState{pos: s.pos, line: int(s.line)} }

// Restore resets the scanner to a previously saved state, dropping any cached
// lookahead — it describes a position this may be moving away from.
func (s *Scanner) Restore(st ScannerState) {
	if s.replayTokens() != nil {
		s.replaySeek(st.pos)

		return
	}

	s.pos = st.pos
	s.line = int32(st.line) //nolint:gosec // line counts are far below 2^31
	s.peeked = false
}

// Peek returns the next raw token, comments and newlines included, without
// advancing.
func (s *Scanner) Peek() Token {
	pos, line := s.pos, s.line
	tok := s.Next()
	s.pos, s.line = pos, line

	return tok
}

// Next returns the next raw token and advances the scanner. It discards any
// token PeekSkipComments has cached: that token is the next token past the
// comments, which is not what this returns, and advancing past it here would
// leave the cached position describing bytes already consumed.
func (s *Scanner) Next() Token {
	s.peeked = false

	return s.next()
}

// next is Next without the cache bookkeeping, for the callers inside this file
// that drive the cache themselves.
func (s *Scanner) next() Token {
	if countScans {
		scanCounts.tokens.Add(1)
	}

	s.skipWhitespaceNoNewline()

	if s.pos >= len(s.src) {
		return Token{Kind: TokEOF, Offset: s.pos, Line: s.line}
	}

	start := s.pos
	startLine := s.line
	ch := s.src[s.pos]

	switch {
	// Most tokens are identifiers, so this is the first test. Nothing below it
	// but the last arms can take a letter, `_` or `$`, so the order is not
	// observable.
	case isIdentStart(ch):
		return s.scanIdent(start, startLine)

	case ch == '\n':
		s.pos++
		s.line++

		return Token{Kind: TokNewline, Value: "\n", Offset: start, Line: startLine}

	case ch == '<' && s.pos+4 < len(s.src) && s.src[s.pos:s.pos+5] == "<!---":
		return s.scanCFComment(start, startLine)

	case ch == '/' && s.pos+1 < len(s.src) && s.src[s.pos+1] == '*':
		return s.scanBlockComment(start, startLine)

	case ch == '/' && s.pos+1 < len(s.src) && s.src[s.pos+1] == '/':
		return s.scanLineComment(start, startLine)

	case ch == '"' || ch == '\'':
		return s.scanString(start, startLine)

	case isDigit(ch):
		return s.scanNumber(start, startLine)

	// Safe navigation. Emitting `?.` as a plain dot is what lets every chain
	// walk in the parser see `svc?.save()` as `svc.save()` — the alternative is
	// a TokQuestion arm in each of the dozen places a chain is walked, and a
	// receiver missed in one of them is recorded as a *bare* call, which then
	// resolves as an unqualified function: a wrong answer rather than a missing
	// one.
	//
	// Adjacency is required, so a ternary keeps its question mark: `a ? .5 : 1`
	// is unaffected, and `a ?.5` is not something anyone writes.
	case ch == '?' && s.pos+1 < len(s.src) && s.src[s.pos+1] == '.':
		s.pos += 2

		return Token{Kind: TokDot, Value: ".", Offset: start, Line: startLine}

	// Static member access. Unlike `?.` this is *not* folded into a dot: the
	// qualifier is a component, not a variable holding one, so the call site it
	// produces carries a component rather than a receiver name.
	case ch == ':' && s.pos+1 < len(s.src) && s.src[s.pos+1] == ':':
		s.pos += 2

		return Token{Kind: TokDoubleColon, Value: "::", Offset: start, Line: startLine}

	default:
		s.pos++
		kind := charToKind(ch)

		return Token{Kind: kind, Value: singleByteStrings[ch], Offset: start, Line: startLine}
	}
}

// singleByteStrings holds the one-character string for every byte value, so
// tokenising punctuation reads one instead of building one.
//
// `string(ch)` on a byte allocates, and the default branch above is every
// operator, brace, paren, comma and semicolon in the file: 29.8 million
// allocations on the script benchmark, 42% of every object the parse allocated.
//
// Built with string(rune(i)) rather than from the byte, because that is what the
// conversion it replaces means: for a byte at or above 0x80 the result is the
// two-byte UTF-8 encoding of that code point, not the byte itself. Building it
// the other way would quietly change the token value for every non-ASCII byte
// the scanner does not otherwise recognise.
var singleByteStrings = func() [256]string {
	var table [256]string

	for i := range table {
		table[i] = string(rune(i))
	}

	return table
}()

// NextSkipComments returns the next non-comment, non-newline token, taking the
// one PeekSkipComments already scanned when there is one.
//
// The scanning loop is written out here rather than shared with
// PeekSkipComments through a helper that also reports what it did to
// LastBlockComment. That helper cost more than the cache saved on this path:
// skipPastScope takes tokens without ever peeking, so it always misses, and
// handing back a Token plus a string and a bool copied 64 bytes through an
// extra frame for every token in every function body the parser skips.
func (s *Scanner) NextSkipComments() Token {
	if s.replayTokens() != nil {
		return s.replayNext()
	}

	if s.peeked {
		s.peeked = false
		s.pos, s.line = s.peekPos, s.peekLine

		if s.peekSetComment {
			s.LastBlockComment = s.peekComment
		}

		return s.peekTok
	}

	for {
		tok := s.next()
		switch tok.Kind {
		case TokBlockComment:
			s.LastBlockComment = tok.Value
			s.commentSeq++

			continue
		case TokCFComment, TokLineComment, TokNewline:
			continue
		default:
			if s.aux != nil && s.aux.refs != nil {
				s.aux.refs.see(tok)
			}

			return tok
		}
	}
}

// PeekSkipComments peeks at the next non-comment, non-newline token, caching it
// so the matching NextSkipComments does not scan the same bytes again.
func (s *Scanner) PeekSkipComments() Token {
	if s.replayTokens() != nil {
		return (*s.aux.replay)[s.peekPos]
	}

	if s.peeked {
		return s.peekTok
	}

	pos, line := s.pos, s.line
	seq := s.commentSeq
	tok := s.NextSkipComments()

	s.peekTok, s.peekPos, s.peekLine = tok, s.pos, s.line
	// Whether the scan assigned LastBlockComment, not whether the value came
	// out different: two identical block comments in a row would look like no
	// assignment at all, and the replay below would then let an intervening
	// clear stand where the old re-scan overwrote it.
	s.peekComment, s.peekSetComment = s.LastBlockComment, s.commentSeq != seq
	s.peeked = true
	s.pos, s.line = pos, line

	return tok
}

// bytesAfterPeek are the first two bytes after the peeked token, past
// spaces, tabs and newlines, with 0 for past the end. Nothing moves, so the
// peek stays cached. It answers "could an `=` follow" without a save and
// restore, which drop the peek; a comment in between reads as '/', a no.
func (s *Scanner) bytesAfterPeek() (first, second byte) {
	i := s.peekPos
	for i < len(s.src) && (s.src[i] == ' ' || s.src[i] == '\t' || s.src[i] == '\r' || s.src[i] == '\n') {
		i++
	}

	if i < len(s.src) {
		first = s.src[i]
	}

	if i+1 < len(s.src) {
		second = s.src[i+1]
	}

	return first, second
}

func (s *Scanner) skipWhitespaceNoNewline() {
	for s.pos < len(s.src) {
		ch := s.src[s.pos]
		if ch == ' ' || ch == '\t' || ch == '\r' {
			s.pos++
		} else {
			break
		}
	}
}

func (s *Scanner) scanCFComment(start int, startLine int32) Token {
	s.pos = SkipCFMLComment(s.src, start)
	s.line += int32(strings.Count(s.src[start:s.pos], "\n")) //nolint:gosec // a comment's line count fits

	return Token{Kind: TokCFComment, Value: s.src[start:s.pos], Offset: start, Line: startLine}
}

func (s *Scanner) scanBlockComment(start int, startLine int32) Token {
	s.pos += 2 // skip /*
	for s.pos < len(s.src) {
		if s.src[s.pos] == '*' && s.pos+1 < len(s.src) && s.src[s.pos+1] == '/' {
			s.pos += 2

			break
		}

		if s.src[s.pos] == '\n' {
			s.line++
		}

		s.pos++
	}

	return Token{Kind: TokBlockComment, Value: s.src[start:s.pos], Offset: start, Line: startLine}
}

func (s *Scanner) scanLineComment(start int, startLine int32) Token {
	s.pos += 2 // skip //

	// A bare CR ends a line too. Five of the 5,629 corpus files use CR-only
	// endings, and in one of them the first `//` in the file swallowed
	// everything after it — the whole of ColdBox's EventHandler.cfc, which is
	// 2.5KB on what this scanner read as a single line.
	//
	// Only the comment's *end* moves. Line numbers still count `\n` alone,
	// which is what tree-sitter does, so the two keep agreeing about where a
	// call is; changing that is a question about editor positions rather than
	// about parsing, and these files are 0.09% of the corpus.
	for s.pos < len(s.src) && s.src[s.pos] != '\n' && s.src[s.pos] != '\r' {
		s.pos++
	}

	return Token{Kind: TokLineComment, Value: s.src[start:s.pos], Offset: start, Line: startLine}
}

// maxStringNesting bounds the mutual recursion between scanQuoted and
// scanHashExpr. A string holds an expression holds a string, and the nesting is
// driven by the source, so — as with maxArgNesting — Go's inability to recover
// from stack exhaustion is what makes a cap necessary rather than tidy.
const maxStringNesting = 32

func (s *Scanner) scanString(start int, startLine int32) Token {
	// A `#` inside a string opens an expression, and a string may be opened
	// inside *that*: `"#DayOfWeek("{ts '2000-1-1'}")#"` is one token, and
	// closing it at the inner quote left `"#DayOfWeek("` — so the interpolation
	// had no closing `#` to find and the call in it was invisible — 3,165 sites
	// over 461 files on the corpus, measured in .ai/docs/PARSER-GAPS.md §3.3.
	//
	// It is **off unless the text is known to be CFScript**, because text that
	// is not reaches this function: parseFuncBody hands a tag function's raw
	// body to the script parser, and there a `#` opens nothing. Applied to
	// markup the rule is actively wrong —
	//
	//	<a href="#top">x</a><a href="#bot">y</a>
	//
	// pairs the two fragment hashes and swallows the markup between them into
	// one string token. That is a wrong answer where the old behaviour was
	// merely a coarse one, so the callers that know they hold CFScript opt in
	// with asCFScript and everything else keeps the plain scan.
	//
	// The scan is speculative even then: when the nesting does not close before
	// EOF the attempt is abandoned and the plain quote-to-quote scan runs from
	// the same place, so a token can never be worse than it was.
	if s.interpAt(start) {
		savedPos, savedLine := s.pos, s.line
		if s.scanQuoted(0) {
			return Token{Kind: TokString, Value: s.src[start:s.pos], Offset: start, Line: startLine}
		}

		s.pos, s.line = savedPos, savedLine
	}

	s.scanQuotedPlain()

	return Token{Kind: TokString, Value: s.src[start:s.pos], Offset: start, Line: startLine}
}

// scanQuotedPlain consumes a quoted string, taking the first matching quote that
// is not doubled as the end.
//
// **CFML escapes a quote by doubling it and has no backslash escape at all.**
// The scanner honoured `\\` instead, which is C's rule and not this language's,
// so a string ending in a backslash — a Windows path, a regex class, the
// `listLast( uri, "/\\" )` idiom — did not close where it ends. It closed at the
// *next* quote anywhere in the file, swallowing every call in between: one
// two-character string cost 333 call sites in one corpus component. Doubling is
// checked from inside the string, so a bare `""` is still the empty string and
// `""""` is a string holding one quote.
func (s *Scanner) scanQuotedPlain() {
	q := s.src[s.pos]
	s.pos++

	for s.pos < len(s.src) {
		switch s.src[s.pos] {
		case q:
			if s.pos+1 < len(s.src) && s.src[s.pos+1] == q {
				s.pos += 2

				continue
			}

			s.pos++

			return
		case '\n':
			s.line++
			s.pos++
		default:
			s.pos++
		}
	}
}

// scanQuoted consumes a quoted string, stepping over any #...# expression in it
// rather than through it. Reports whether the string closed.
func (s *Scanner) scanQuoted(depth int) bool {
	if depth >= maxStringNesting {
		return false
	}

	q := s.src[s.pos]
	s.pos++

	for s.pos < len(s.src) {
		switch s.src[s.pos] {
		case q:
			// A doubled quote is CFML's escape; see scanQuotedPlain.
			if s.pos+1 < len(s.src) && s.src[s.pos+1] == q {
				s.pos += 2

				continue
			}

			s.pos++

			return true
		case '#':
			// `##` is CFML's escaped hash and opens nothing.
			if s.pos+1 < len(s.src) && s.src[s.pos+1] == '#' {
				s.pos += 2

				continue
			}

			if !s.scanHashExpr(depth + 1) {
				return false
			}
		case '\n':
			s.line++
			s.pos++
		default:
			s.pos++
		}
	}

	return false
}

// scanHashExpr consumes a #...# expression from its opening hash, including any
// string opened inside it. Reports whether it closed.
func (s *Scanner) scanHashExpr(depth int) bool {
	if depth >= maxStringNesting {
		return false
	}

	s.pos++ // the opening #

	for s.pos < len(s.src) {
		switch s.src[s.pos] {
		case '#':
			s.pos++

			return true
		case '"', '\'':
			if !s.scanQuoted(depth + 1) {
				return false
			}
		case '\n':
			s.line++
			s.pos++
		default:
			s.pos++
		}
	}

	return false
}

func (s *Scanner) scanNumber(start int, startLine int32) Token {
	for s.pos < len(s.src) && (isDigit(s.src[s.pos]) || s.src[s.pos] == '.') {
		s.pos++
	}

	return Token{Kind: TokNumber, Value: s.src[start:s.pos], Offset: start, Line: startLine}
}

func (s *Scanner) scanIdent(start int, startLine int32) Token {
	// On a local, so the loop keeps its position and the source in registers
	// instead of reading and writing them through the receiver per byte.
	src, pos := s.src, s.pos
	for pos < len(src) && isIdentPart(src[pos]) {
		pos++
	}

	s.pos = pos

	return Token{Kind: TokIdent, Value: src[start:pos], Offset: start, Line: startLine}
}

// Rest returns the remaining unscanned source from current position.
func (s *Scanner) Rest() string {
	if s.pos >= len(s.src) {
		return ""
	}

	return s.src[s.pos:]
}

func isDigit(ch byte) bool { return ch >= '0' && ch <= '9' }

// identBits classifies every byte once. An identifier is most of a script's
// bytes and isIdentPart ran up to five range tests on each; this is one load.
const (
	identStartBit = 1 << iota
	identPartBit
)

var identBits = func() [256]uint8 {
	var table [256]uint8

	for i := range table {
		ch := byte(i)

		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_' || ch == '$' {
			table[i] |= identStartBit | identPartBit
		}

		if ch >= '0' && ch <= '9' {
			table[i] |= identPartBit
		}
	}

	return table
}()

func isIdentStart(ch byte) bool { return identBits[ch]&identStartBit != 0 }
func isIdentPart(ch byte) bool  { return identBits[ch]&identPartBit != 0 }

func charToKind(ch byte) TokenKind {
	switch ch {
	case '(':
		return TokLParen
	case ')':
		return TokRParen
	case '{':
		return TokLBrace
	case '}':
		return TokRBrace
	case '[':
		return TokLBracket
	case ']':
		return TokRBracket
	case '.':
		return TokDot
	case ',':
		return TokComma
	case ';':
		return TokSemicolon
	case '=':
		return TokEquals
	case '<':
		return TokLT
	case '>':
		return TokGT
	case '/':
		return TokSlash
	case '#':
		return TokHash
	case ':':
		return TokColon
	case '?':
		return TokQuestion
	case '!':
		return TokBang
	case '&':
		return TokAmpersand
	case '|':
		return TokPipe
	case '+':
		return TokPlus
	case '-':
		return TokMinus
	case '*':
		return TokStar
	case '%':
		return TokPercent
	case '^':
		return TokCaret
	case '@':
		return TokAt
	default:
		return TokOther
	}
}

// identEq does a case-insensitive comparison of a token value to a keyword.
func identEq(val, keyword string) bool {
	return strings.EqualFold(val, keyword)
}

// sourceScannerRange scans the bytes [from, to) of content as NewSourceScanner
// scans the whole of it, and reports the offset its tokens are relative to.
// script is whether content is a script file (isScriptFile, which the caller
// has already asked, since it reads the file). For a script file only the
// range is tokenized, read as script, as the file is. For any other file, or a
// range that is empty or outside the text, the whole text is scanned, as its
// regions need, and the base is 0.
func sourceScannerRange(content string, from, to int, script bool) (sc *Scanner, base int) {
	if !script || from < 0 || to > len(content) || from >= to {
		return newSourceScanner(content, script), 0
	}

	sc = NewScanner(content[from:to])
	sc.interpStrings = true

	return sc, from
}
