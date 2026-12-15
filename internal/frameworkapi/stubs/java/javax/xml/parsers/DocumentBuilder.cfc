// Stub for javax.xml.parsers.DocumentBuilder
component {
	any function parse(required any input, string systemId) {}
	any function newDocument() {}
	any function getDOMImplementation() {}
	boolean function isNamespaceAware() {}
	boolean function isValidating() {}
	void function setEntityResolver(required any er) {}
	void function setErrorHandler(required any eh) {}
	void function reset() {}
}
