// Stub for javax.xml.parsers.DocumentBuilderFactory
component {
	javax.xml.parsers.DocumentBuilderFactory function newInstance(string factoryClassName, any classLoader) {}
	javax.xml.parsers.DocumentBuilder function newDocumentBuilder() {}
	void function setNamespaceAware(required boolean awareness) {}
	boolean function isNamespaceAware() {}
	void function setValidating(required boolean validating) {}
	boolean function isValidating() {}
	void function setIgnoringComments(required boolean ignoreComments) {}
	void function setIgnoringElementContentWhitespace(required boolean whitespace) {}
	void function setCoalescing(required boolean coalescing) {}
	void function setExpandEntityReferences(required boolean expandEntityRef) {}
	void function setFeature(required string name, required boolean value) {}
	boolean function getFeature(required string name) {}
	void function setAttribute(required string name, required any value) {}
	void function setSchema(required any schema) {}
	void function setXIncludeAware(required boolean state) {}
}
