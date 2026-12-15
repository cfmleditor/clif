// Stub for java.util.concurrent.CountDownLatch
component {
	java.util.concurrent.CountDownLatch function init(required numeric count) {}
	any function await(numeric timeout, any unit) {}
	void function countDown() {}
	numeric function getCount() {}
}
