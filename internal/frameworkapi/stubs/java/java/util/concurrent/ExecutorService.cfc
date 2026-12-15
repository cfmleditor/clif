// Stub for java.util.concurrent.ExecutorService
component {
	void function execute(required any command) {}
	any function submit(required any task, any result) {}
	array function invokeAll(required any tasks, numeric timeout, any unit) {}
	any function invokeAny(required any tasks, numeric timeout, any unit) {}
	void function shutdown() {}
	array function shutdownNow() {}
	boolean function isShutdown() {}
	boolean function isTerminated() {}
	boolean function awaitTermination(required numeric timeout, required any unit) {}
}
