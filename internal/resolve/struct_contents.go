package resolve

import (
	"strconv"
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// structWrite is one value a function puts in a local struct: under key,
// lowercased, or under a computed one, "". value has no tokens for a write
// deeper in the struct, `held.key.x = 1`.
type structWrite struct {
	key   string
	value appendValue
}

// structHeld is the component a local struct holds under key, or under any key
// when key is "": one the function around line starts with a literal or
// structNew() and fills itself. As with appendedElement, one value that is not
// typed, or one use that may put anything else in it, leaves the answer "".
func (r *Resolver) structHeld(name, key string, line uint32, caller string, pr *parser.ParseResult, baseDir string, depth int) string {
	name = localPart(name)
	if depth > maxAppendedDepth || name == "" || strings.ContainsAny(name, ".[( ") {
		return ""
	}

	scope, ok := enclosingScope(pr, line)
	if !ok || !pr.FuncDeclaresLocal(scope.Start, scope.End, name) {
		return ""
	}

	writes, _ := pr.Memo("resolve.structWrites\x00"+strconv.Itoa(scope.Start)+"\x00"+strings.ToLower(name), func() any {
		return structWrites(significantTokens(sourceText(pr.Content, scope.Start, scope.End+1)), name)
	}).([]structWrite)

	var values []appendValue

	for _, w := range writes {
		if key != "" && w.key != "" && !strings.EqualFold(w.key, key) {
			continue
		}

		if len(w.value.tokens) == 0 {
			return ""
		}

		values = append(values, w.value)
	}

	return r.valuesComponent(values, scope.Start, caller, pr, baseDir, depth)
}

// structWrites is every value tokens, a function's, put in the struct name, or
// nil when they use it in a way that may put anything else in it.
func structWrites(tokens []parser.Token, name string) []structWrite {
	if handedOver(tokens, name) {
		return nil
	}

	var writes []structWrite

	for i, first := range localUses(tokens, name) {
		added, ok := structUse(tokens, i, first)
		if !ok || len(writes)+len(added) > maxAppendedValues {
			return nil
		}

		writes = append(writes, added...)
	}

	return writes
}

// structUse is the values the use of a struct at tokens[i], which starts at
// first, puts in it. ok is false for one that may put others in it: a struct
// is passed and assigned by reference, so any use not known to only read it.
func structUse(tokens []parser.Token, i, first int) (writes []structWrite, ok bool) {
	if i+1 >= len(tokens) {
		return nil, false
	}

	switch next := tokens[i+1]; {
	case isAssignedAt(tokens, i+1):
		if next.Kind != parser.TokEquals {
			return nil, false
		}

		return literalWrites(statementValue(tokens, i+1))
	case next.Kind == parser.TokLBracket || next.Kind == parser.TokDot:
		return structPathUse(tokens, i)
	}

	if first == 0 {
		return nil, false
	}

	prev := tokens[first-1]
	if isWord(prev, "in") || isWord(prev, "return") || isWord(prev, "cfreturn") {
		return nil, true
	}

	if prev.Kind != parser.TokLParen || first < 2 {
		return nil, false
	}

	if first >= 3 && tokens[first-3].Kind == parser.TokDot {
		return nil, false // a method, whatever it is called
	}

	fn := strings.ToLower(tokens[first-2].Value)
	if fn == "structinsert" || fn == "structupdate" {
		return keyedArgs(tokens, first-1, 1)
	}

	return nil, structReaders[fn]
}

// structPathUse is structUse for `held.key …` and `held[ key ] …`.
func structPathUse(tokens []parser.Token, i int) (writes []structWrite, ok bool) {
	var key string

	at := i + 1

	if tokens[at].Kind == parser.TokDot {
		if at+1 >= len(tokens) || tokens[at+1].Kind != parser.TokIdent {
			return nil, false
		}

		key = strings.ToLower(tokens[at+1].Value)

		if at+2 < len(tokens) && tokens[at+2].Kind == parser.TokLParen {
			if key == "insert" || key == "update" {
				return keyedArgs(tokens, at+2, 0)
			}

			return nil, structReaders["struct"+key]
		}

		at += 2
	} else {
		last := matchingBracket(tokens, at)
		if last < 0 {
			return nil, false
		}

		key = literalKey(tokens[at+1 : last])
		at = last + 1
	}

	if isAssignedAt(tokens, at) {
		v, given := valueOf(statementValue(tokens, at))
		if !given || tokens[at].Kind != parser.TokEquals {
			return nil, false
		}

		return []structWrite{{key: key, value: v}}, true
	}

	// A write deeper down makes the key a struct when nothing is there yet.
	for deeper := at; at < len(tokens); {
		switch {
		case tokens[at].Kind == parser.TokDot && at+1 < len(tokens) && tokens[at+1].Kind == parser.TokIdent:
			at += 2
		case tokens[at].Kind == parser.TokLBracket && matchingBracket(tokens, at) > 0:
			at = matchingBracket(tokens, at) + 1
		default:
			if at > deeper && isAssignedAt(tokens, at) {
				return []structWrite{{key: key}}, true
			}

			return nil, true
		}
	}

	return nil, true
}

// keyedArgs is the write of a call whose `(` is at open, its key and value the
// arguments from skip on.
func keyedArgs(tokens []parser.Token, open, skip int) (writes []structWrite, ok bool) {
	args, closed := callArgs(tokens, open)
	if !closed || len(args) < skip+2 {
		return nil, false
	}

	v, given := valueOf(args[skip+1])

	return []structWrite{{key: literalKey(args[skip]), value: v}}, given
}

// literalKey is the key a string literal spells, lowercased, or "" for a
// computed one.
func literalKey(tokens []parser.Token) string {
	if len(tokens) != 1 || tokens[0].Kind != parser.TokString || len(tokens[0].Value) < 2 || strings.Contains(tokens[0].Value, "#") {
		return ""
	}

	return strings.ToLower(tokens[0].Value[1 : len(tokens[0].Value)-1])
}

// literalWrites is the keys and values of a struct literal, none for
// structNew( … ). ok is false for any other value, and for a spread.
func literalWrites(expr []parser.Token) (writes []structWrite, ok bool) {
	if len(expr) < 2 {
		return nil, false
	}

	if isWord(expr[0], "structNew") {
		return nil, expr[1].Kind == parser.TokLParen && matchingParen(expr, 1) == len(expr)-1
	}

	if expr[0].Kind != parser.TokLBrace || matchingBrace(expr, 0) != len(expr)-1 {
		return nil, false
	}

	if len(expr) == 2 {
		return nil, true
	}

	for _, piece := range producerSplit(expr[1 : len(expr)-1]) {
		if len(piece) < 3 || piece[1].Kind != parser.TokColon && piece[1].Kind != parser.TokEquals {
			return nil, false
		}

		key := literalKey(piece[:1])
		if piece[0].Kind == parser.TokIdent {
			key = strings.ToLower(piece[0].Value)
		}

		v, _ := valueOf(piece[2:])
		writes = append(writes, structWrite{key: key, value: v})
	}

	return writes, true
}

// structReaders are the functions that leave the struct they are given first
// as it was, or only take from it. `held.count()` is structCount.
var structReaders = map[string]bool{
	"structkeyexists": true, "structcount": true, "structisempty": true, "structkeylist": true, "structkeyarray": true,
	"structfind": true, "structdelete": true, "structclear": true, "structlen": true, "structlength": true,
	"isstruct": true, "isnull": true, "isempty": true, "len": true, "serializejson": true, "writedump": true, "isdefined": true,
}

// localStructKey is the component a member read of a local struct,
// `held.key`, or a keyed one, `held[]`, holds.
func (r *Resolver) localStructKey(variable string, line uint32, caller string, pr *parser.ParseResult, baseDir string, tr *callTrace, ctx lookupCtx) string {
	name, key := keyedReceiverStem(variable), ""
	if name == "" {
		var ok bool
		if name, key, ok = strings.Cut(localPart(variable), "."); !ok || key == "" || strings.ContainsAny(key, ".[(") {
			return ""
		}
	}

	comp := r.structHeld(name, key, line, caller, pr, baseDir, ctx.depth)
	if comp != "" {
		tr.addf("resolved %q to %q: what the function puts in %q", variable, comp, name)
	}

	return comp
}
