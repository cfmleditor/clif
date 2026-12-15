// Stub for javax.xml.validation.SchemaFactory
component {
	javax.xml.validation.SchemaFactory function newInstance(required string schemaLanguage, string factoryClassName, any classLoader) {}
	javax.xml.validation.Schema function newSchema(any schemaSource) {}
	void function setFeature(required string name, required boolean value) {}
	boolean function getFeature(required string name) {}
	void function setProperty(required string name, required any object) {}
	any function getProperty(required string name) {}
	void function setErrorHandler(required any errorHandler) {}
	void function setResourceResolver(required any resourceResolver) {}
}
