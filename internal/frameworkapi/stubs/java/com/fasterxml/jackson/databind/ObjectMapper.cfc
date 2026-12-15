// Stub for com.fasterxml.jackson.databind.ObjectMapper
component {
	com.fasterxml.jackson.databind.ObjectMapper function init(any jf) {}
	com.fasterxml.jackson.databind.JsonNode function readTree(required any content) {}
	any function readValue(required any src, required any valueType) {}
	string function writeValueAsString(required any value) {}
	any function writeValueAsBytes(required any value) {}
	void function writeValue(required any resultFileOrStream, required any value) {}
	any function writerWithDefaultPrettyPrinter() {}
	com.fasterxml.jackson.databind.JsonNode function createObjectNode() {}
	com.fasterxml.jackson.databind.JsonNode function createArrayNode() {}
	com.fasterxml.jackson.databind.JsonNode function valueToTree(required any fromValue) {}
	any function treeToValue(required any n, required any valueType) {}
	any function convertValue(required any fromValue, required any toValueType) {}
	com.fasterxml.jackson.databind.ObjectMapper function configure(required any f, required boolean state) {}
	com.fasterxml.jackson.databind.ObjectMapper function registerModule(required any module) {}
}
