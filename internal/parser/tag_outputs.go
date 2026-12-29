// The attributes of the CFML tags that name a variable the tag sets.

package parser

import "strings"

// tagOutputs is, for each tag that sets a variable, the attributes that name
// it: <cfquery name="q" result="r">. Those of one engine count for both.
var tagOutputs = map[string][]string{
	"cfadmin":                {"returnvariable"},
	"cfcache":                {"name", "metadata"},
	"cfcatch":                {"name"},
	"cfchart":                {"name"},
	"cfcollection":           {"name"},
	"cfdbinfo":               {"name"},
	"cfdirectory":            {"name"},
	"cfdocument":             {"name"},
	"cfexchangecalendar":     {"name", "result"},
	"cfexchangecontact":      {"name", "result"},
	"cfexchangeconversation": {"name"},
	"cfexchangefolder":       {"name", "result"},
	"cfexchangemail":         {"name", "result"},
	"cfexchangetask":         {"name", "result", "results"},
	"cfexecute":              {"variable", "errorvariable", "result", "exitcodevariable"},
	"cffeed":                 {"name", "query", "properties", "xmlvar"},
	"cffile":                 {"variable", "result"},
	"cfftp":                  {"name", "result"},
	"cfhtmltopdf":            {"name"},
	"cfhttp":                 {"result", "name"},
	"cfimage":                {"name", "structname"},
	"cfimap":                 {"name"},
	"cfindex":                {"name", "status"},
	"cfinvoke":               {"returnvariable"},
	"cfldap":                 {"name"},
	"cflock":                 {"result"},
	"cfloop":                 {"index", "item", "key", "value"},
	"cfmodule":               {"returnvariable"},
	"cfntauthenticate":       {"result"},
	"cfoauth":                {"result"},
	"cfobject":               {"name"},
	"cfpdf":                  {"name"},
	"cfpop":                  {"name"},
	"cfprocparam":            {"variable"},
	"cfprocresult":           {"name"},
	"cfquery":                {"name", "result"},
	"cfregistry":             {"variable", "name"},
	"cfreport":               {"name"},
	"cfsavecontent":          {"variable"},
	"cfschedule":             {"result"},
	"cfsearch":               {"name", "status"},
	"cfsetting":              {"info"},
	"cfsharepoint":           {"name"},
	"cfspreadsheet":          {"query", "name"},
	"cfstoredproc":           {"result"},
	"cftimer":                {"variable"},
	"cfwddx":                 {"output"},
	"cfxml":                  {"variable"},
	"cfzip":                  {"name", "variable"},
}

// TagOutputs is the attributes of the tag called name, `cfquery` in any case,
// that name a variable it sets. What is returned is shared and must not be
// changed.
func TagOutputs(name string) []string {
	var buf foldScratch

	return tagOutputs[string(buf.lowerFold(name))]
}

// scriptTagOutputs is TagOutputs for a tag written in script, `query` or
// `cfquery`, in lower case.
func scriptTagOutputs(name string) []string {
	if strings.HasPrefix(name, "cf") {
		return tagOutputs[name]
	}

	return tagOutputs["cf"+name]
}

// OutputTagNames is the tags that set a variable an attribute names.
func OutputTagNames() []string {
	names := make([]string, 0, len(tagOutputs))
	for name := range tagOutputs {
		names = append(names, name)
	}

	return names
}
