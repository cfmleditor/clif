package cfdebug

import (
	"fmt"
	"strings"
)

// Engine is the CFML engine behind a server.
type Engine string

// The engines clif debug tells apart. Only Adobe ColdFusion is debuggable
// here: the debugger reads its compiled-template classes (cf<name>2e<ext>...),
// its page context and its scope fields. Lucee has its own debugger, so it is
// recognised only to be turned away with that pointer; BoxLang is not
// supported and is not recognised.
const (
	EngineUnknown Engine = ""
	EngineAdobe   Engine = "adobe"
	EngineLucee   Engine = "lucee"
)

// Supported reports whether the debugger can debug the engine.
func (e Engine) Supported() bool { return e == EngineAdobe }

// String names the engine for a message.
func (e Engine) String() string {
	switch e {
	case EngineAdobe:
		return "Adobe ColdFusion"
	case EngineLucee:
		return "Lucee"
	case EngineUnknown:
		return "an unidentified engine"
	}

	return "an unidentified engine"
}

// engineMarkers are class-signature prefixes that only one engine's runtime
// loads, and that it loads at startup, before any template is requested.
var engineMarkers = []struct {
	prefix string
	engine Engine
}{
	{"Lcoldfusion/runtime/", EngineAdobe},
	{"Llucee/runtime/", EngineLucee},
}

// engineOf recognises the engine from one loaded class's signature.
func engineOf(sig string) Engine {
	for _, m := range engineMarkers {
		if strings.HasPrefix(sig, m.prefix) {
			return m.engine
		}
	}

	return EngineUnknown
}

// UnsupportedEngineError says the server runs an engine the debugger cannot
// debug, or one other than the project declared.
type UnsupportedEngineError struct {
	Found, Want Engine
	// Declared is set when Found came from the project's config, not from
	// the server.
	Declared bool
}

func (e *UnsupportedEngineError) Error() string {
	if e.Want != EngineUnknown && e.Found != EngineUnknown && e.Want != e.Found {
		return fmt.Sprintf("the server runs %s but the project's cfmlEngine is %s; check the port and the config", e.Found, e.Want)
	}

	who := "the server runs"
	if e.Declared {
		who = "the project's cfmlEngine is"
	}

	if e.Found == EngineLucee {
		return who + " Lucee: this attach reads an Adobe ColdFusion JVM. For Lucee set cfmlEngine to lucee (or --engine lucee): clif then talks to Lucee's own debugger"
	}

	return fmt.Sprintf("%s %s, and clif debug supports Adobe ColdFusion only", who, e.Found)
}

// DeclaredEngine parses a configured engine name ("adobe" or "lucee";
// "" is unspecified).
func DeclaredEngine(name string) Engine {
	switch Engine(strings.ToLower(strings.TrimSpace(name))) {
	case EngineAdobe:
		return EngineAdobe
	case EngineLucee:
		return EngineLucee
	case EngineUnknown:
		return EngineUnknown
	}

	return EngineUnknown
}

// CheckEngine decides whether a debugger may attach, given the engine the
// project declares (EngineUnknown: not declared) and the one detected on the
// server (EngineUnknown: could not tell). A declared engine the debugger does
// not support is refused without connecting; a detected one is refused unless
// it is Adobe's; an engine that cannot be told is allowed, so a server that has
// loaded no engine classes yet is not turned away.
func CheckEngine(declared, found Engine) error {
	switch {
	case declared != EngineUnknown && !declared.Supported():
		return &UnsupportedEngineError{Found: declared, Declared: true}
	case found != EngineUnknown && !found.Supported():
		return &UnsupportedEngineError{Found: found, Want: declared}
	case declared != EngineUnknown && found != EngineUnknown && declared != found:
		return &UnsupportedEngineError{Found: found, Want: declared}
	}

	return nil
}
