package route

import (
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
	"github.com/cfmleditor/clif/internal/parser"
)

// listingCalls are the functions of a Wheels controller's config() that are
// given methods of it by name, a list of them: filters( through = "login",
// only = "edit,save" ).
var listingCalls = []string{"filters", "verifies", "protectsfromforgery", "useslayout", "caches", "onlyprovides"}

// listingArgs are the arguments that hold such a list.
var listingArgs = []string{"through", "only", "except", "action", "actions", "handler"}

// ListedNames is where a controller's source gives the framework the method
// name in a list of them, as byte offsets: in a call of listingCalls with the
// wheels preset, or in what a ColdBox handler sets, `this.prehandler_only`
// and the keys of `this.allowedMethods`. A method left behind there would be
// one its filter no longer guards.
func (c *Config) ListedNames(content, name string) [][2]int {
	if !c.PerApplication || c.Subsystems || parser.IndexFold(content, name) < 0 {
		return nil
	}

	var out [][2]int

	for i := 0; i < len(content); {
		if next := parser.SkipOpaque(content, i); next > i {
			i = next

			continue
		}

		if !lex.IsWordStart(content[i]) {
			i++

			continue
		}

		end := i
		for end < len(content) && lex.IsWord(content[end]) {
			end++
		}

		word, at := strings.ToLower(content[i:end]), lex.SkipSpace(content, end)
		i = end

		switch {
		case at >= len(content):
		case c.ControllerActions && content[at] == '(' && slices.Contains(listingCalls, word):
			spans, next, ok := stringsInCall(content, at)
			if !ok {
				continue
			}

			for _, span := range spans {
				if span.start < span.end && !span.nested && (span.arg == "" || slices.Contains(listingArgs, span.arg)) {
					out = append(out, listed(content, span.start, span.end, name)...)
				}
			}

			i = next
		case !c.ControllerActions && content[at] == '=' && (strings.HasSuffix(word, "_only") || strings.HasSuffix(word, "_except")):
			at = lex.SkipSpace(content, at+1)
			if at < len(content) && (content[at] == '"' || content[at] == '\'') {
				if end := parser.SkipOpaque(content, at); end > at {
					out = append(out, listed(content, at+1, end-1, name)...)
				}
			}
		case !c.ControllerActions && content[at] == '=' && word == "allowedmethods":
			out = append(out, keyed(content, lex.SkipSpace(content, at+1), name)...)
		}
	}

	return out
}

// listed is where the comma-separated content[from:to] holds name.
func listed(content string, from, to int, name string) [][2]int {
	var out [][2]int

	for from <= to {
		end := to
		if comma := strings.IndexByte(content[from:to], ','); comma >= 0 {
			end = from + comma
		}

		start := lex.SkipSpace(content[:end], from)
		if item := strings.TrimRight(content[start:end], " \t\r\n"); strings.EqualFold(item, name) {
			out = append(out, [2]int{start, start + len(item)})
		}

		from = end + 1
	}

	return out
}

// keyed is where the struct literal at open has the key name.
func keyed(content string, open int, name string) [][2]int {
	if open >= len(content) || content[open] != '{' {
		return nil
	}

	var out [][2]int

	key, depth := true, 0

	for i := open + 1; i < len(content); {
		c := content[i]
		next := parser.SkipOpaque(content, i)

		start, stop := i, i
		if next > i && (c == '"' || c == '\'') {
			start, stop = i+1, next-1
		}

		for next <= i && stop < len(content) && lex.IsWord(content[stop]) {
			stop++
		}

		if key && depth == 0 && strings.EqualFold(content[start:stop], name) {
			out = append(out, [2]int{start, stop})
		}

		switch {
		case next > i:
			i = next
		case stop > i:
			i = stop
		default:
			i++
		}

		switch c {
		case ',':
			key = true
		case '=', ':':
			key = false
		case '{', '[', '(':
			depth++
		case '}', ']', ')':
			if depth == 0 {
				return out
			}

			depth--
		}
	}

	return out
}
