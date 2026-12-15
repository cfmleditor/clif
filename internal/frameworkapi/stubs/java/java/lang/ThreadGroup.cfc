// Stub for java.lang.ThreadGroup
component {
	java.lang.ThreadGroup function init(required any parentOrName, string name) {}
	string function getName() {}
	java.lang.ThreadGroup function getParent() {}
	numeric function getMaxPriority() {}
	void function setMaxPriority(required numeric pri) {}
	boolean function isDaemon() {}
	void function setDaemon(required boolean daemon) {}
	numeric function activeCount() {}
	numeric function activeGroupCount() {}
	numeric function enumerate(required array list, boolean recurse) {}
	void function interrupt() {}
	boolean function parentOf(required any g) {}
}
