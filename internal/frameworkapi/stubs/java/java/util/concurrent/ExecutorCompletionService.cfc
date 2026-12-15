// Stub for java.util.concurrent.ExecutorCompletionService
component {
	java.util.concurrent.ExecutorCompletionService function init(required any executor, any completionQueue) {}
	any function submit(required any task, any result) {}
	any function take() {}
	any function poll(numeric timeout, any unit) {}
}
