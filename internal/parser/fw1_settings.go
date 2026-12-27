package parser

import "strings"

// diLocations is the folders an FW/1 application's settings name for DI/1 to
// search, however they are written: `variables.framework.diLocations = "a,b"`,
// `variables.framework = { diLocations = [ "a", "b" ] }`, or the struct given
// to `new framework.one( … )`. The settings nearest the top are the
// application's; those further in are a subsystem's. ok is false when none is
// a literal.
func diLocations(content string) (locations []string, ok bool) {
	sc := NewSourceScanner(content)
	depth, best := 0, -1

	for {
		t := sc.NextSkipComments()

		switch t.Kind {
		case TokEOF:
			return locations, best >= 0
		case TokLBrace, TokLParen, TokLBracket:
			depth++
		case TokRBrace, TokRParen, TokRBracket:
			depth--
		case TokIdent, TokString:
			if !strings.EqualFold(strings.Trim(t.Value, `"'`), "diLocations") || best >= 0 && depth >= best {
				continue
			}

			ahead := *sc
			if found, literal := diLocationsValue(&ahead); literal {
				locations, best = found, depth
			}
		default:
		}
	}
}

// diLocationsValue is the list or the array of strings the scanner, just past
// the setting's name, assigns it.
func diLocationsValue(sc *Scanner) (locations []string, ok bool) {
	t := sc.NextSkipComments()
	if t.Kind == TokRBracket { // framework[ "diLocations" ]
		t = sc.NextSkipComments()
	}

	if t.Kind != TokEquals && t.Kind != TokColon {
		return nil, false
	}

	add := func(literal string) bool {
		text, ok := stringLiteral(literal)
		if ok {
			locations = append(locations, splitPathList(text)...)
		}

		return ok
	}

	t = sc.NextSkipComments()
	if t.Kind == TokString {
		return locations, add(t.Value) && sc.PeekSkipComments().Kind != TokAmpersand && len(locations) > 0
	}

	if t.Kind != TokLBracket {
		return nil, false
	}

	for {
		switch t = sc.NextSkipComments(); t.Kind {
		case TokString:
			if !add(t.Value) {
				return nil, false
			}
		case TokComma:
		case TokRBracket:
			return locations, len(locations) > 0
		default:
			return nil, false
		}
	}
}

// isFW1 reports whether content is an FW/1 application: it extends
// framework.one, or makes one, as FW/1's skeleton does.
func isFW1(content string) bool {
	one := func(name string) bool {
		name = strings.ToLower(strings.Trim(strings.ReplaceAll(name, "/", "."), "."))

		return name == "framework.one" || strings.HasSuffix(name, ".framework.one")
	}

	if one(mappingParentName(content)) {
		return true
	}

	sc := NewSourceScanner(content)

	for {
		t := sc.NextSkipComments()
		if t.Kind == TokEOF {
			return false
		}

		if t.Kind != TokIdent || !identEq(t.Value, "new") {
			continue
		}

		ahead := *sc
		if t = ahead.NextSkipComments(); t.Kind == TokIdent && one(dottedRest(&ahead, t.Value)) {
			return true
		}
	}
}
