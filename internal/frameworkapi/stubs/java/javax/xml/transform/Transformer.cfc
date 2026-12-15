// Stub for javax.xml.transform.Transformer
component {
	void function transform(required any xmlSource, required any outputTarget) {}
	void function setParameter(required string name, required any value) {}
	any function getParameter(required string name) {}
	void function clearParameters() {}
	void function setOutputProperty(required string name, required string value) {}
	string function getOutputProperty(required string name) {}
	void function setOutputProperties(required any oformat) {}
	void function reset() {}
}
