// Where a file names a component to a framework or the ORM, which finds it by its file's name.

package parser

import (
	"cmp"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/lex"
)

// NameKind is what reads an InjectedName.
type NameKind uint8

// The kinds: WireBox, by an id or a binder's path, which may be
// `#moduleMapping#.models.X`; DI/1, by a bean's name or the name of a property
// it may inject; Wheels, by a model's name or that of an association, which
// leads to one; and the ORM, by an entity's name.
const (
	NameWireBox NameKind = iota
	NamePath
	NameBean
	NameProperty
	NameModel
	NameAssociation
	NameEntity
)

// InjectedName is a component a file names to a framework.
type InjectedName struct {
	Name  string // `UserService`, `UserService@api`, or a binder's `models.UserService`
	Start int    // the offset of Name, or where an id would go when Implied
	Kind  NameKind

	// Alone marks an association given its name by position and nothing else:
	// another argument can be given it only once that is named.
	Alone bool

	// Implied marks `property name="userService" inject;`, whose id is the
	// property's name.
	Implied bool
}

// nameWords are what a file that names a component so has one of.
var nameWords = []string{"inject", "getInstance", "getModel", "map", "getBean", "property", "model", "hasMany", "belongsTo", "hasOne", "entityNew", "entityLoad"}

// MayInject reports whether text may hold an InjectedName.
func MayInject(text string) bool {
	return slices.ContainsFunc(nameWords, func(word string) bool { return lex.IndexFold(text, word) >= 0 })
}

// EnclosingRegion returns the narrowest region of content that contains byte offset at.
func EnclosingRegion(content string, at int) (Region, bool) {
	var (
		best        Region
		hasBest     bool
		fallback    Region
		hasFallback bool
	)

	for _, reg := range ClassifyRegions(content) {
		end := reg.Offset + len(reg.Text)
		if at >= reg.Offset && at < end {
			if !hasBest || len(reg.Text) < len(best.Text) {
				best, hasBest = reg, true
			}

			continue
		}

		if at == end {
			if !hasFallback || len(reg.Text) < len(fallback.Text) {
				fallback, hasFallback = reg, true
			}
		}
	}

	if hasBest {
		return best, true
	}

	return fallback, hasFallback
}

// InjectedNamesInRegion scans a slice text starting at byte offset base whose
// region kind has already been classified as kind.
func InjectedNamesInRegion(text string, base int, kind RegionKind) []InjectedName {
	if !MayInject(text) {
		return nil
	}

	names := injectedInRegion(nil, text, base, kind)
	slices.SortStableFunc(names, func(a, b InjectedName) int { return cmp.Compare(a.Start, b.Start) })

	return names
}

func injectedInRegion(names []InjectedName, text string, base int, kind RegionKind) []InjectedName {
	switch kind {
	case RegionScript:
		names = injectedTokens(names, text, base, false)
		names = injectedDocs(names, text, base)
	case RegionTag:
		for _, tag := range CFTags(text, "cfset", "cfreturn", "cfif", "cfelseif", "cfargument", "cfproperty") {
			if !tag.Close {
				names = injectedTokens(names, tag.Text(), base+tag.Start, true)
			}
		}
	case RegionSkip:
	}

	return names
}

// InjectedNames is every place content names a component to a framework or
// the ORM, in order. Whether it does is the caller's to ask: a name is read by
// the function it is given to. Of WireBox's injection DSL it reads what names a
// component: `id:`, `model:` and `provider:`.
func InjectedNames(content string) []InjectedName {
	var names []InjectedName

	if !MayInject(content) {
		return nil
	}

	for _, reg := range ClassifyRegions(content) {
		names = injectedInRegion(names, reg.Text, reg.Offset, reg.Kind)
	}

	slices.SortStableFunc(names, func(a, b InjectedName) int { return cmp.Compare(a.Start, b.Start) })

	return names
}

// injectedTokens reads the calls and the inject attributes of src.
func injectedTokens(names []InjectedName, src string, base int, inTag bool) []InjectedName {
	tokens := allTokens(src)
	property := "" // the name of the property whose statement this is

	for i := range tokens {
		t := &tokens[i]
		rest := tokens[i+1:]

		switch t.Kind {
		case TokSemicolon, TokLBrace, TokRBrace, TokLParen, TokRParen:
			property = ""
		default:
		}

		if !inTag && property != "" && i > 0 && LineEndsStatement(tokens[i-1], *t) {
			continuesProperty := t.Kind == TokIdent && (len(rest) > 0 && rest[0].Kind == TokEquals ||
				strings.EqualFold(t.Value, "inject") && (len(rest) == 0 || rest[0].Kind != TokLParen))
			if !continuesProperty {
				property = ""
			}
		}

		if t.Kind != TokIdent {
			continue
		}

		switch strings.ToLower(t.Value) {
		case "property", "cfproperty":
			if i > 0 && (tokens[i-1].Kind == TokDot || tokens[i-1].Kind == TokEquals || tokens[i-1].Kind == TokColon) {
				continue
			}

			if len(rest) > 0 && (rest[0].Kind == TokColon || rest[0].Kind == TokEquals || rest[0].Kind == TokLParen) {
				continue
			}

			property = ""
			if name := attributeValue(rest, "name"); name != nil {
				property = stringText(name)
				names = append(names, InjectedName{Name: property, Start: base + name.Offset + 1, Kind: NameProperty})
			} else if n := slices.IndexFunc(rest, func(t Token) bool { return t.Kind != TokIdent && t.Kind != TokDot }); n > 0 && rest[n].Kind == TokSemicolon {
				// property userService;
				names = append(names, InjectedName{Name: rest[n-1].Value, Start: base + rest[n-1].Offset, Kind: NameProperty})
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
				names = append(names, InjectedName{Name: stringText(path), Start: base + path.Offset + 1, Kind: NamePath})
			}
		default:
			names = namedToFunction(names, t.Value, rest, base)
		}
	}

	return names
}

// namedToFunction reads a call of a function that is given the name of a bean,
// a Wheels model or an entity.
func namedToFunction(names []InjectedName, function string, rest []Token, base int) []InjectedName {
	add := func(t *Token, kind NameKind, alone bool) {
		if t != nil && stringText(t) != "" && !strings.Contains(stringText(t), "#") {
			names = append(names, InjectedName{Name: stringText(t), Start: base + t.Offset + 1, Kind: kind, Alone: alone})
		}
	}

	switch strings.ToLower(function) {
	case "getbean", "containsbean":
		add(firstArgument(rest, "beanName"), NameBean, false)
	case "model":
		add(firstArgument(rest, "name"), NameModel, false)
	case "hasmany", "belongsto", "hasone":
		last := closingParen(rest)
		if last < 2 {
			return names
		}

		if model := attributeValue(rest[1:last], "modelName"); model != nil {
			add(model, NameModel, false)
		} else {
			add(firstArgument(rest, "name"), NameAssociation, last == 2)
		}
	case "entitynew", "entityload", "entityloadbypk":
		add(firstArgument(rest, "entityName"), NameEntity, false)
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
