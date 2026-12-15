// Stub for javax.xml.validation.Validator
component {
	void function validate(required any source, any result) {}
	void function reset() {}
	void function setFeature(required string name, required boolean value) {}
	boolean function getFeature(required string name) {}
	void function setProperty(required string name, required any object) {}
	any function getProperty(required string name) {}
	void function setErrorHandler(required any errorHandler) {}
	void function setResourceResolver(required any resourceResolver) {}
}
