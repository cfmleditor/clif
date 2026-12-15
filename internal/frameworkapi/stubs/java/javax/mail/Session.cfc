// Stub for javax.mail.Session
component {
	javax.mail.Session function getInstance(required any props, any authenticator) {}
	javax.mail.Session function getDefaultInstance(required any props, any authenticator) {}
	any function getStore(any protocol) {}
	javax.mail.Transport function getTransport(any protocol) {}
	java.util.Properties function getProperties() {}
	string function getProperty(required string name) {}
	void function setDebug(required boolean debug) {}
	boolean function getDebug() {}
}
