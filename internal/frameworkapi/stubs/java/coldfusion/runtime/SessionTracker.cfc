// Stub for coldfusion.runtime.SessionTracker
component {
	numeric function getSessionCount() {}
	struct function getSessionCollection(required string appName) {}
	any function getSession(required string appName, required string sessId) {}
	void function cleanUp(required string appName, required string sessId) {}
}
