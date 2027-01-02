package docs

import (
	"maps"
	"slices"
	"strings"

	"github.com/cfmleditor/clif/internal/nativetype"
)

// MemberFunction represents a function callable via dot notation on a type.
type MemberFunction struct {
	Name  string // e.g. "append"
	Entry *Entry // the underlying built-in entry (e.g. arrayAppend)
}

// typePrefixes maps CFML type names to their function name prefixes.
var typePrefixes = []string{
	"array", "string", "struct", "query", "list", "image", "spreadsheet",
}

var memberFuncs map[string][]MemberFunction // type -> member functions

// Member is a function's member-function form as the doc sources record it
// (`member_details`): Name called on a value of Type is Function.
type Member struct {
	Type     string // the doc sources' type name, lowercased: "string", "datetime", "any"
	Name     string // e.g. "reFindNoCase"
	Function string // e.g. "rEFindNoCase"
}

// members maps a type to its member functions, by lowercased name, each to
// the native type its function returns ("" when that is no help: any, void,
// or a boolean a chaining member does not really return).
var members map[string]map[string]string

// receivers maps a function's lowercased name to the type of value it is a
// member of.
var receivers map[string]string

func init() {
	buildMemberFuncs()
	buildMembers()
}

func buildMembers() {
	members = map[string]map[string]string{}
	receivers = map[string]string{}

	for _, m := range builtinMembers() {
		if members[m.Type] == nil {
			members[m.Type] = map[string]string{}
		}

		receivers[strings.ToLower(m.Function)] = m.Type

		ret := ""
		if e := funcMap[strings.ToLower(m.Function)]; e != nil {
			ret = memberReturn(e.Returns)
		}

		members[m.Type][strings.ToLower(m.Name)] = ret
	}

	// Completion and the report's built-in names read memberFuncs, so the
	// recorded members join it beside the ones read from a name's prefix.
	for _, m := range builtinMembers() {
		e := funcMap[strings.ToLower(m.Function)]
		if e == nil || slices.ContainsFunc(memberFuncs[m.Type], func(mf MemberFunction) bool { return strings.EqualFold(mf.Name, m.Name) }) {
			continue
		}

		memberFuncs[m.Type] = append(memberFuncs[m.Type], MemberFunction{Name: m.Name, Entry: e})
	}
}

// memberReturn is the native type name a member's function returns, when it
// is one a value keeps: Lucee's chaining members (`arr.append( 1 ).append( 2 )`)
// return the receiver where the function returns a boolean, so a boolean, a
// void and an any say nothing.
func memberReturn(returns string) string {
	switch strings.ToLower(returns) {
	case "string":
		return "string"
	case "number", "numeric":
		return "numeric"
	case "array", "struct", "query":
		return strings.ToLower(returns)
	case "date", "datetime":
		return "date"
	default:
		return ""
	}
}

// memberValueTypes are the CFML values a member recorded for any value is
// called on. A Java handle (a connection, a result set) has its own contract.
var memberValueTypes = map[string]bool{
	"string": true, "numeric": true, "boolean": true, "array": true, "struct": true,
	"query": true, "datetime": true, "xml": true, "image": true,
}

// IsMemberOf reports whether the doc sources record method as a member
// function of a value of type typ, a native type's name ("string", "date"),
// and the native type it returns ("" when that says nothing). Lucee's
// `"abc".reFindNoCase( "b" )` is one; cfdocs records few, so the hand-kept
// contracts in internal/nativetype stay the first answer.
func IsMemberOf(typ, method string) (ret string, ok bool) {
	var tbuf, mbuf [64]byte

	t, m := lowerASCII(tbuf[:0], typ), lowerASCII(mbuf[:0], method)

	switch string(t) {
	case "void":
		// Nothing is called on the result of a function returning nothing.
		return "", false
	case "date":
		// The sources call a date a datetime.
		t = append(t[:0], "datetime"...)
	}

	if ret, ok = members[string(t)][string(m)]; ok {
		return ret, true
	}

	if memberValueTypes[string(t)] {
		ret, ok = members["any"][string(m)]
	}

	return ret, ok
}

// lowerASCII appends s lowercased to buf, which a caller keeps on the stack,
// so a lookup by a mixed-case name allocates nothing.
func lowerASCII(buf []byte, s string) []byte {
	for i := range len(s) {
		c := s[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}

		buf = append(buf, c)
	}

	return buf
}

// Receiver is the position among e's parameters of the value a member call
// (`name.left( 3 )`) is made on, which its arguments leave out, and whether e
// can be called that way.
func (e *Entry) Receiver() (param int, ok bool) {
	typ, ok := receivers[strings.ToLower(e.Name)]
	if !ok || len(e.Params) == 0 {
		return 0, false
	}

	// find( substring, string ) and dateAdd( datepart, number, date ) do not
	// take it first.
	for _, same := range []func(p *Param) bool{
		func(p *Param) bool { return strings.EqualFold(p.Name, typ) },
		func(p *Param) bool {
			return strings.EqualFold(p.Type, typ) || strings.EqualFold(p.Type, "any") || strings.EqualFold(p.Type, "object")
		},
	} {
		for i := range e.Params {
			if same(&e.Params[i]) {
				return i, true
			}
		}
	}

	return 0, true
}

// valueType is the type of CFML value a native component is
// (`$builtin.native.array` is an array), or "" for a component, a Java handle
// or a value of no known type.
func valueType(component string) string {
	name, ok := strings.CutPrefix(component, "$builtin.")
	if !ok {
		return ""
	}

	typ := memberType(name)
	if typ == "date" {
		typ = "datetime"
	}

	if !memberValueTypes[typ] {
		return ""
	}

	return typ
}

// IsStruct reports whether the native component is a struct.
func IsStruct(component string) bool { return valueType(component) == "struct" }

// ValueMembers are the member functions of the CFML value component is: an
// array's for `$builtin.native.array`. None when it is no such value.
func ValueMembers(component string) []MemberFunction {
	typ := valueType(component)
	if typ == "" {
		return nil
	}

	var out []MemberFunction

	for _, from := range []string{typ, "any"} {
		for _, mf := range memberFuncs[from] {
			// Of the names read from a function's prefix, only the ones the
			// docs show as a member: arrayNew is no `rows.new()`.
			if _, recorded := members[from][strings.ToLower(mf.Name)]; !recorded && mf.Entry.Member == "" {
				continue
			}

			if !slices.ContainsFunc(out, func(have MemberFunction) bool { return strings.EqualFold(have.Name, mf.Name) }) {
				out = append(out, mf)
			}
		}
	}

	return out
}

// ValueMember is what a call to the member function name on the CFML value
// component is reads as: the function it is, under the member's name, without
// the parameter the value takes the place of. nil when it has no such member.
func ValueMember(component, name string) *Entry {
	for _, mf := range ValueMembers(component) {
		if !strings.EqualFold(mf.Name, name) {
			continue
		}

		e := *mf.Entry
		e.Name, e.Syntax = mf.Name, ""

		at, _ := mf.Entry.Receiver()
		if len(e.Params) > 0 {
			e.Params = slices.Delete(slices.Clone(e.Params), at, at+1)
		}

		// `rows.append( 1 )` is the array, where arrayAppend is a boolean.
		if ret, ok := LookupBuiltinMethodReturn(component, name); ok {
			if typ, ok := strings.CutPrefix(ret, nativetype.Prefix); ok && memberValueTypes[typ] {
				e.Returns = typ
			}
		}

		return &e
	}

	return nil
}

func buildMemberFuncs() {
	memberFuncs = make(map[string][]MemberFunction)

	for i := range entries {
		e := &entries[i]
		if e.Type != "function" {
			continue
		}

		lower := strings.ToLower(e.Name)
		for _, prefix := range typePrefixes {
			if strings.HasPrefix(lower, prefix) && len(lower) > len(prefix) {
				memberName := strings.ToLower(e.Name[len(prefix):len(prefix)+1]) + e.Name[len(prefix)+1:]
				memberFuncs[prefix] = append(memberFuncs[prefix], MemberFunction{
					Name:  memberName,
					Entry: e,
				})

				break
			}
		}
	}
}

// AllMemberFunctions returns member functions for all types (used when type is unknown).
func AllMemberFunctions() []MemberFunction {
	keys := slices.Sorted(maps.Keys(memberFuncs))

	total := 0
	for _, k := range keys {
		total += len(memberFuncs[k])
	}

	out := make([]MemberFunction, 0, total)
	for _, k := range keys {
		out = append(out, memberFuncs[k]...)
	}

	return out
}

// MemberFunctionsForType returns member functions for a specific type.
func MemberFunctionsForType(typeName string) []MemberFunction {
	return memberFuncs[strings.ToLower(typeName)]
}
