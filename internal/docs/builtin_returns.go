package docs

import "slices"

import "github.com/cfmleditor/clif/internal/nativetype"

import "strings"

// BuiltinObject defines the methods available on an object returned by a built-in function.
type BuiltinObject struct {
	Methods []string
}

// builtinReturnObjects maps built-in CF function names to their return object methods.
var builtinReturnObjects = map[string]*BuiltinObject{
	// File object (from fileOpen)
	"fileopen": {Methods: []string{
		"close", "readline", "readbinary", "read", "write", "writeline",
		"seek", "iseof", "setencoding", "getpath",
		"getresource", "getmode", "getstatus", "getsize", "getmetadata",
	}},
	// Spreadsheet object
	"spreadsheetnew": {Methods: []string{
		"addrow", "addrows", "addcolumn", "addimage", "addinfo", "addfreezepane",
		"addpagebreaks", "addsheet", "addsplitpane",
		"deleterow", "deleterows", "deletecolumn", "deletecolumns",
		"formatrow", "formatrows", "formatcolumn", "formatcolumns", "formatcell", "formatcellrange",
		"getcellvalue", "getcellformula", "setcellvalue", "setcellformula", "setcellcomment",
		"getcolumncount", "getrowcount",
		"mergecells", "setactivesheet", "setactivesheetnumber",
		"setcolumnwidth", "setrowheight", "setheader", "setfooter",
		"shiftrows", "shiftcolumns",
		"removesheet", "renamesheet",
		"write",
	}},
	"spreadsheetread": {Methods: []string{
		"addrow", "addrows", "addcolumn", "addimage", "addinfo", "addfreezepane",
		"addpagebreaks", "addsheet", "addsplitpane",
		"deleterow", "deleterows", "deletecolumn", "deletecolumns",
		"formatrow", "formatrows", "formatcolumn", "formatcolumns", "formatcell", "formatcellrange",
		"getcellvalue", "getcellformula", "setcellvalue", "setcellformula", "setcellcomment",
		"getcolumncount", "getrowcount",
		"mergecells", "setactivesheet", "setactivesheetnumber",
		"setcolumnwidth", "setrowheight", "setheader", "setfooter",
		"shiftrows", "shiftcolumns",
		"removesheet", "renamesheet",
		"write",
	}},
	// Image object
	"imageread": {Methods: []string{
		"drawbeveledrect", "rotatedrawingaxis", "sheardrawingaxis", "copy", "writebase64", "getimagebytes", "clearrect",
		"resize", "scaletofit", "crop", "rotate", "flip", "transpose",
		"blur", "sharpen", "grayscale", "negative", "overlay",
		"setdrawingcolor", "setdrawingstroke", "setdrawingtransparency",
		"drawtext", "drawline", "drawlines", "drawpoint",
		"drawrect", "drawroundrect", "drawoval", "drawarc", "drawcubiccurve", "drawquadraticcurve",
		"getwidth", "getheight", "getexifmetadata", "getiptcmetadata", "getbase64string",
		"info", "paste", "translate", "writeto", "write",
		"addborder", "setantialiasing", "setbackgroundcolor",
	}},
	"imagenew": {Methods: []string{
		"drawbeveledrect", "rotatedrawingaxis", "sheardrawingaxis", "copy", "writebase64", "getimagebytes", "clearrect",
		"resize", "scaletofit", "crop", "rotate", "flip", "transpose",
		"blur", "sharpen", "grayscale", "negative", "overlay",
		"setdrawingcolor", "setdrawingstroke", "setdrawingtransparency",
		"drawtext", "drawline", "drawlines", "drawpoint",
		"drawrect", "drawroundrect", "drawoval", "drawarc", "drawcubiccurve", "drawquadraticcurve",
		"getwidth", "getheight", "getexifmetadata", "getiptcmetadata", "getbase64string",
		"info", "paste", "translate", "writeto", "write",
		"addborder", "setantialiasing", "setbackgroundcolor",
	}},
	"imagecaptcha": {Methods: []string{
		"write", "writeto",
	}},
	// Query object
	"querynew": {Methods: []string{
		"addrow", "addcolumn", "deleterow", "deletecolumn",
		"setcell", "getrow", "sort", "filter", "reduce", "map", "each",
		"recordcount", "columnlist", "getcolumnnames",
		"getcell", "columnexists",
	}},
	"queryexecute": {Methods: []string{
		"addrow", "addcolumn", "deleterow", "deletecolumn",
		"setcell", "getrow", "sort", "filter", "reduce", "map", "each",
		"recordcount", "columnlist", "getcolumnnames",
		"getcell", "columnexists",
	}},
	// Thread object (via cfthread)
	"threadnew": {Methods: []string{
		"join", "terminate", "getoutput", "getstatus",
	}},
	// HTTP response
	"httpservice": {Methods: []string{
		"send", "setmethod", "seturl", "addparam",
		"getprefix", "setresolveurls", "settimeout",
	}},
	// Cloud service object (S3, etc.)
	"getcloudservice": {Methods: []string{
		"root", "downloadobject", "downloadtofile", "uploadobject", "deleteobject",
		"listobjects", "getobjectmetadata", "copyobject",
	}},
	// XML object
	"xmlparse": {Methods: []string{
		"createcdatasection", "createelement", "createtextnode", "createcomment", "createattribute",
		"getdocumenturi", "getxmlversion", "getxmlstandalone", "getstricterrorchecking", "gettextcontent",
		"getdocumentelement", "getelementsbytagname", "getelementbyid", "importnode", "adoptnode",
		"appendchild", "removechild", "replacechild", "insertbefore", "clonenode", "getfirstchild",
		"getlastchild", "getchildnodes", "getattributes", "getnodename", "getnodevalue", "getnodetype",
		"getparentnode", "haschildnodes", "normalize", "getdoctype", "getimplementation", "getxmlencoding",
		"setxmlversion", "setxmlstandalone", "setdocumenturi",
		"search", "transform", "tostring", "getnode", "keyexists",
		"xmlroot", "xmlchildren", "xmlattributes", "xmltext",
	}},
	"xmlnew": {Methods: []string{
		"createcdatasection", "createelement", "createtextnode", "createcomment", "createattribute",
		"getdocumenturi", "getxmlversion", "getxmlstandalone", "getstricterrorchecking", "gettextcontent",
		"getdocumentelement", "getelementsbytagname", "getelementbyid", "importnode", "adoptnode",
		"appendchild", "removechild", "replacechild", "insertbefore", "clonenode", "getfirstchild",
		"getlastchild", "getchildnodes", "getattributes", "getnodename", "getnodevalue", "getnodetype",
		"getparentnode", "haschildnodes", "normalize", "getdoctype", "getimplementation", "getxmlencoding",
		"setxmlversion", "setxmlstandalone", "setdocumenturi",
		"search", "transform", "tostring", "getnode", "keyexists",
		"xmlroot", "xmlchildren", "xmlattributes", "xmltext",
	}},
}

// LookupBuiltinReturnComponent returns a synthetic component name for a built-in
// function's return value, or empty string if not mapped.
func LookupBuiltinReturnComponent(funcName string) string {
	if component := nativetype.Producer(funcName); component != "" {
		return component
	}

	if _, ok := builtinReturnObjects[strings.ToLower(funcName)]; ok {
		return "$builtin." + strings.ToLower(funcName)
	}

	// A function documented to return `any` returns a value of no shape the
	// documentation gives: dynamic, as a factory's result is.
	if e, ok := LookupFunction(funcName); ok && strings.EqualFold(e.Returns, "any") && !anyIsNarrower[strings.ToLower(funcName)] {
		return "$any"
	}

	return ""
}

// memberType is the value type whose recorded members a builtin's value has:
// a native value's own, and a query for the functions that build one.
func memberType(funcName string) string {
	if typ, ok := strings.CutPrefix(funcName, "native."); ok {
		return typ
	}

	switch strings.ToLower(funcName) {
	case "querynew", "queryexecute":
		return "query"
	case "imagenew", "imageread", "imagecaptcha":
		return "image"
	case "xmlnew", "xmlparse":
		return "xml"
	}

	return ""
}

// LookupBuiltinMethod returns true if the given function returns an object
// that has the specified method.
func LookupBuiltinMethod(funcName, method string) bool {
	if _, ok := nativetype.Method("$builtin."+funcName, method); ok {
		return true
	}

	// A CFML member function of the native value: `s.reFindNoCase( … )`.
	if typ := memberType(funcName); typ != "" {
		if _, ok := IsMemberOf(typ, method); ok {
			return true
		}
	}

	obj := builtinReturnObjects[strings.ToLower(funcName)]
	if obj == nil {
		return false
	}

	m := strings.ToLower(method)

	return slices.Contains(obj.Methods, m)
}

// LookupBuiltinMethodReturn follows a known native method's result. Older
// producer tables have no result contract and retain their erased result.
func LookupBuiltinMethodReturn(component, method string) (string, bool) {
	if ret, ok := nativetype.Method(component, method); ok {
		return ret, true
	}

	// A recorded member returns what its function does, so a call chained on
	// it is still checked: `s.lcase().buildAdminLink()`.
	if typ := memberType(strings.TrimPrefix(component, "$builtin.")); typ != "" {
		if ret, ok := IsMemberOf(typ, method); ok {
			if ret == "" {
				return "$any", true
			}

			return nativetype.Type(ret), true
		}
	}

	if name, ok := strings.CutPrefix(component, "$builtin."); ok && LookupBuiltinMethod(name, method) {
		return "$any", true
	}

	return "", false
}

// anyIsNarrower are the functions documented to return `any` whose result is
// in fact the shape of an argument or one of a short list, so the resolver
// reads them itself (createObject, duplicate) or deliberately leaves a call on
// their result diagnosed (deserializeJSON, directoryList).
var anyIsNarrower = map[string]bool{
	"createobject": true, "duplicate": true, "deserializejson": true, "directorylist": true,
}
