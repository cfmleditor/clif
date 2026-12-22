package lint

import (
	"strings"
	"sync"

	"github.com/cfmleditor/clif/internal/parser"
)

// tokenCache keeps the tokens of each piece of script the rules read in one
// file. A dozen rules walk the same regions and function bodies, and each
// tokenised them for itself, which was over half of what a lint allocated.
// Nobody may change a list it returns. A nil cache reads the text each time.
type tokenCache struct {
	mu    sync.Mutex
	lists map[tokenKey][]parser.Token
}

type tokenKey struct {
	text   string
	hashed bool // as scanCFMLScriptTokens reads it
}

// minCachedText is the shortest text worth keeping: below it, reading again
// costs about what finding the last reading does.
const minCachedText = 64

// of is text's tokens, comments skipped, as parser.NewSourceScanner reads it.
func (c *tokenCache) of(text string) []parser.Token {
	if c == nil || len(text) < minCachedText {
		return sourceTokens(text)
	}

	return c.get(tokenKey{text: text}, sourceTokens)
}

// hashed is text's tokens as scanCFMLScriptTokens reads it: a string holding
// #...# whole.
func (c *tokenCache) hashed(text string) []parser.Token {
	if !strings.Contains(text, "#") && !strings.Contains(text, "<!---") {
		return c.of(text)
	}

	if c == nil || len(text) < minCachedText {
		return scanCFMLScriptTokens(text)
	}

	return c.get(tokenKey{text: text, hashed: true}, scanCFMLScriptTokens)
}

func (c *tokenCache) get(key tokenKey, read func(string) []parser.Token) []parser.Token {
	c.mu.Lock()
	defer c.mu.Unlock()

	toks, ok := c.lists[key]
	if !ok {
		if c.lists == nil {
			c.lists = map[tokenKey][]parser.Token{}
		}

		toks = read(key.text)
		c.lists[key] = toks
	}

	return toks
}

// sourceTokens reads text to its end.
func sourceTokens(text string) []parser.Token {
	sc := parser.NewSourceScanner(text)
	toks := make([]parser.Token, 0, len(text)/8+4)

	for t := sc.NextSkipComments(); t.Kind != parser.TokEOF; t = sc.NextSkipComments() {
		toks = append(toks, t)
	}

	return toks
}
