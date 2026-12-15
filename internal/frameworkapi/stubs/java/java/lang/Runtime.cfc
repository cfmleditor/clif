// Stub for java.lang.Runtime
component {
	java.lang.Runtime function getRuntime() {}
	numeric function availableProcessors() {}
	numeric function freeMemory() {}
	numeric function totalMemory() {}
	numeric function maxMemory() {}
	void function gc() {}
	void function runFinalization() {}
	any function exec(required any command, array envp, any dir) {}
	void function addShutdownHook(required any hook) {}
	boolean function removeShutdownHook(required any hook) {}
	void function exit(required numeric status) {}
	void function halt(required numeric status) {}
	any function version() {}
}
