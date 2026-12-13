package resolve

import (
	"strings"

	"github.com/cfmleditor/clif/internal/parser"
)

// Public static methods from Lucee core (4602447). Require the literal
// class qualifier so a mapped component or instance cannot inherit the API.
func luceeRuntimeStatic(comp string, call *parser.CallSite, pr *parser.ParseResult) bool {
	if call.Component != comp || call.Variable != "" || len(call.Chain) != 0 || pr == nil || !call.HasSpan || int(call.StartByte) > len(pr.Content) {
		return false
	}

	switch comp + "::" + call.FuncName {
	case "lucee.runtime.op.Caster::cfTypeToClass",
		"lucee.runtime.instrumentation.InstrumentationFactory::getInstrumentation",
		"lucee.runtime.functions.other.GeneratePBKDFKey::getSupportedAlgorithms":
		return strings.HasSuffix(pr.Content[:call.StartByte], comp+"::")
	}

	return false
}
