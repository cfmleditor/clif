// Stub for javax.xml.xpath.XPath
component {
	any function compile(required string expression) {}
	any function evaluate(required string expression, required any item, any returnType) {}
	void function setNamespaceContext(required any nsContext) {}
	void function reset() {}
}
