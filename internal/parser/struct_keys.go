package parser

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
)

// StructKeys are the keys content names of what the variable at uses holds, or,
// with a path, of the struct at that path in it: `a` and `b` of `s` for
// `s = { a: 1 }` and `s.b`, `c` of path `a` for `s.a.c`. uses are where the
// variable is named. A name that is called is a method, and the one after
// the dot at byte dot, which completion is asked about, is none yet. Each is given once,
// as first written.
func StructKeys(content string, uses []VarOccurrence, path []string, dot int) []string {
	var (
		keys []string
		seen = map[string]bool{}
	)

	add := func(key string) {
		if lower := strings.ToLower(key); isPlainKey(key) && !seen[lower] {
			seen[lower] = true

			keys = append(keys, key)
		}
	}

	for _, use := range uses {
		at, rest := use.End, path

		for {
			key, from, end := memberAt(content, at)
			if key == "" || from == dot {
				break
			}

			if len(rest) == 0 {
				if next := lex.SkipSpace(content, end); next == len(content) || content[next] != '(' {
					add(key)
				} else if strings.EqualFold(key, "keyExists") {
					add(stringAt(content, lex.SkipSpace(content, next+1)))
				}

				break
			}

			if !strings.EqualFold(key, rest[0]) {
				break
			}

			at, rest = end, rest[1:]
		}

		if len(rest) == 0 {
			add(structFunctionKey(content, use, at))
		}

		if open := assignedLiteral(content, at); open >= 0 {
			for _, key := range literalKeys(content[open:], rest) {
				add(key)
			}
		}
	}

	return keys
}

// memberAt is the member written at byte at, `.name`, `?.name` or `["name"]`,
// where its dot or bracket is, and where it ends. "" for none.
func memberAt(content string, at int) (name string, from, end int) {
	from = lex.SkipSpace(content, at)
	if strings.HasPrefix(content[from:], "?.") {
		from++
	}

	if from == len(content) || content[from] != '.' && content[from] != '[' {
		return "", 0, 0
	}

	start := lex.SkipSpace(content, from+1)

	if content[from] == '.' {
		end = start
		for end < len(content) && lex.IsIdent(content[end]) {
			end++
		}

		return content[start:end], from, end
	}

	name = stringAt(content, start)
	if name == "" {
		return "", 0, 0
	}

	end = lex.SkipSpace(content, start+len(name)+2)
	if end == len(content) || content[end] != ']' {
		return "", 0, 0
	}

	return name, from, end + 1
}

// assignedLiteral is where the struct literal given to what ends at byte at
// opens, or -1.
func assignedLiteral(content string, at int) int {
	at = lex.SkipSpace(content, at)
	if at == len(content) || content[at] != '=' {
		return -1
	}

	if at = lex.SkipSpace(content, at+1); at == len(content) || content[at] != '{' {
		return -1
	}

	return at
}

// literalKeys are the keys of the struct literal src starts with, or of the
// one at path in it.
func literalKeys(src string, path []string) []string {
	var keys []string

	scanner := NewScanner(src)
	depth, keyed := 0, false // keyed: a key may stand here

	for {
		tok := scanner.NextSkipComments()

		switch tok.Kind {
		case TokEOF:
			return keys
		case TokLBrace, TokLParen, TokLBracket:
			depth++
			keyed = depth == 1

			continue
		case TokRBrace, TokRParen, TokRBracket:
			depth--
			if depth <= 0 {
				return keys
			}
		case TokComma:
			keyed = depth == 1

			continue
		default:
		}

		if !keyed {
			continue
		}

		keyed = false

		if sep := scanner.PeekSkipComments(); sep.Value != ":" && sep.Value != "=" {
			continue
		}

		key := strings.Trim(tok.Value, `"'`)

		if len(path) == 0 {
			keys = append(keys, key)
		} else if strings.EqualFold(key, path[0]) {
			sep := scanner.NextSkipComments()
			if open := lex.SkipSpace(src, sep.Offset+1); open < len(src) && src[open] == '{' {
				return literalKeys(src[open:], path[1:])
			}
		}
	}
}

// structFunctionKey is the key a struct function is given of the struct that
// is its first argument and ends at byte at: `structKeyExists( s, "a" )`.
func structFunctionKey(content string, use VarOccurrence, at int) string {
	comma := lex.SkipSpace(content, at)
	if comma == len(content) || content[comma] != ',' {
		return ""
	}

	start := use.Start
	for start > 0 && (lex.IsIdent(content[start-1]) || content[start-1] == '.') {
		start--
	}

	before, ok := strings.CutSuffix(strings.TrimRight(content[:start], " \t\r\n"), "(")
	if !ok {
		return ""
	}

	name := strings.TrimRight(before, " \t")

	for _, fn := range []string{"structKeyExists", "structInsert", "structUpdate", "structFind", "structDelete"} {
		if cut := len(name) - len(fn); cut >= 0 && strings.EqualFold(name[cut:], fn) {
			return stringAt(content, lex.SkipSpace(content, comma+1))
		}
	}

	return ""
}

// stringAt is the plain string literal at byte at, without its quotes, or "".
func stringAt(content string, at int) string {
	if at >= len(content) || content[at] != '"' && content[at] != '\'' {
		return ""
	}

	text, _, ok := strings.Cut(content[at+1:], content[at:at+1])
	if !ok || !isPlainKey(text) {
		return ""
	}

	return text
}

// isPlainKey reports whether key can be written after a dot.
func isPlainKey(key string) bool {
	return key != "" && (key[0] < '0' || key[0] > '9') &&
		!slices.ContainsFunc([]byte(key), func(c byte) bool { return !lex.IsIdent(c) })
}
