// Stub for java.lang.ProcessHandle
component {
	java.lang.ProcessHandle function current() {}
	any function of(required numeric pid) {}
	java.util.stream.Stream function allProcesses() {}
	numeric function pid() {}
	any function parent() {}
	any function children() {}
	any function descendants() {}
	any function info() {}
	boolean function isAlive() {}
	boolean function destroy() {}
	boolean function destroyForcibly() {}
	boolean function supportsNormalTermination() {}
	java.util.concurrent.CompletableFuture function onExit() {}
}
