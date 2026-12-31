// Where a file names a component to WireBox: by its id, or by its path in a binder.

package parser

import (
	"cmp"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
)

// InjectedName is a component a file asks WireBox for, or maps in a binder.
type InjectedName struct {
	Name  string // `UserService`, `UserService@api`, or a binder's `models.UserService`
	Start int    // the offset of Name, or where an id would go when Implied

	// Path marks a binder's path, which may be `#moduleMapping#.models.X`.
	Path bool

	// Implied marks `property name="userService" inject;`, whose id is the
	// property's name.
	Implied bool
}

// InjectedNames is every place content names a component to WireBox, in
// order: an injection, of a property, an argument or a doc comment, the id
// getInstance() is given, and the path a binder maps. Of the injection DSL it
// reads what names a component: `id:`, `model:` and `provider:`.
func InjectedNames(content string) []InjectedName {
	var names []InjectedName

	if lex.IndexFold(content, "inject") < 0 && lex.IndexFold(content, "getInstance") < 0 && lex.IndexFold(content, "getModel") < 0 &&
		lex.IndexFold(content, "map") < 0 {
		return nil
	}

	for _, reg := range ClassifyRegions(content) {
		switch reg.Kind {
		case RegionScript:
			names = injectedTokens(names, reg.Text, reg.Offset)
			names = injectedDocs(names, reg.Text, reg.Offset)
		case RegionTag:
			for _, tag := range CFTags(reg.Text, "cfset", "cfreturn", "cfif", "cfelseif", "cfargument", "cfproperty") {
				if !tag.Close {
					names = injectedTokens(names, tag.Text(), reg.Offset+tag.Start)
				}
			}
		case RegionSkip:
		}
	}

	slices.SortStableFunc(names, func(a, b InjectedName) int { return cmp.Compare(a.Start, b.Start) })

	return names
}

// injectedTokens reads the calls and the inject attributes of src.
func injectedTokens(names []InjectedName, src string, base int) []InjectedName {
	tokens := allTokens(src)
	property := "" // the name of the property whose statement this is

	for i := range tokens {
		t := &tokens[i]
		rest := tokens[i+1:]

		if t.Kind == TokSemicolon {
			property = ""
		}

		if t.Kind != TokIdent {
			continue
		}

		switch strings.ToLower(t.Value) {
		case "property", "cfproperty":
			property = ""
			if name := attributeValue(rest, "name"); name != nil {
				property = stringText(name)
			}
		case "inject":
			switch {
			case len(rest) > 1 && rest[0].Kind == TokEquals && rest[1].Kind == TokString:
				names = appendInjected(names, stringText(&rest[1]), base+rest[1].Offset+1)
			case property != "" && (len(rest) == 0 || rest[0].Kind != TokEquals && rest[0].Kind != TokColon) && i > 0 && tokens[i-1].Kind != TokDot && tokens[i-1].Kind != TokEquals:
				names = append(names, InjectedName{Name: property, Start: base + t.Offset + len(t.Value), Implied: true})
			}
		case "getinstance", "getmodel":
			if id := firstArgument(rest, "name"); id != nil {
				names = appendInjected(names, stringText(id), base+id.Offset+1)
			}
		case "to", "mappath":
			if path := firstArgument(rest, "path"); path != nil && i > 0 && (tokens[i-1].Kind == TokDot || strings.EqualFold(t.Value, "mapPath")) {
				names = append(names, InjectedName{Name: stringText(path), Start: base + path.Offset + 1, Path: true})
			}
		}
	}

	return names
}

// firstArgument is the literal a call is given first, or by name.
func firstArgument(rest []Token, name string) *Token {
	if len(rest) < 3 || rest[0].Kind != TokLParen {
		return nil
	}

	if rest[1].Kind == TokString {
		if rest[2].Kind == TokComma || rest[2].Kind == TokRParen {
			return &rest[1]
		}

		return nil // the start of an expression
	}

	last := closingParen(rest)
	if last < 0 {
		return nil
	}

	return attributeValue(rest[1:last], name)
}

func stringText(t *Token) string {
	if len(t.Value) < 2 {
		return ""
	}

	return t.Value[1 : len(t.Value)-1]
}

// injectedDocs reads `@inject UserService` and `@users.inject UserService`.
func injectedDocs(names []InjectedName, src string, base int) []InjectedName {
	for from := 0; ; {
		open := strings.Index(src[from:], "/*")
		if open < 0 {
			return names
		}

		open += from

		end := strings.Index(src[open:], "*/")
		if end < 0 {
			return names
		}

		end += open
		from = end

		for at := open; ; {
			next := lex.IndexFold(src[at:end], "inject")
			if next < 0 {
				break
			}

			next += at
			at = next + len("inject")

			if c := src[next-1]; c != '@' && (c != '.' || strings.LastIndexByte(src[open:next], '@') <= strings.LastIndexAny(src[open:next], " \t\n")) {
				continue
			}

			start := at
			for start < end && (src[start] == ' ' || src[start] == '\t') {
				start++
			}

			stop := start
			for stop < end && strings.IndexByte(" \t\r\n*", src[stop]) < 0 {
				stop++
			}

			if start > at && stop > start {
				names = appendInjected(names, src[start:stop], base+start)
			}
		}
	}
}

// appendInjected adds the component that dsl, at start, injects, if it does.
func appendInjected(names []InjectedName, dsl string, start int) []InjectedName {
	id := dsl

	for {
		id = strings.TrimLeft(id, " \t")

		prefix, after, more := strings.Cut(id, ":")
		if !more {
			break
		}

		switch strings.ToLower(prefix) {
		case "id", "model", "provider":
			id = after
		default:
			return names
		}
	}

	start += len(dsl) - len(id)

	if id = strings.TrimSpace(id); id == "" || strings.Contains(id, "#") {
		return names
	}

	return append(names, InjectedName{Name: id, Start: start})
}
