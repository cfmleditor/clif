// Stub for javax.xml.transform.TransformerFactory
component {
	javax.xml.transform.TransformerFactory function newInstance(string factoryClassName, any classLoader) {}
	javax.xml.transform.Transformer function newTransformer(any source) {}
	any function newTemplates(required any source) {}
	void function setFeature(required string name, required boolean value) {}
	boolean function getFeature(required string name) {}
	void function setAttribute(required string name, required any value) {}
	any function getAttribute(required string name) {}
	void function setURIResolver(required any resolver) {}
	void function setErrorListener(required any listener) {}
}
