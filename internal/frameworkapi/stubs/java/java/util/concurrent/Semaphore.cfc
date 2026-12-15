// Stub for java.util.concurrent.Semaphore
component {
	java.util.concurrent.Semaphore function init(required numeric permits, boolean fair) {}
	void function acquire(numeric permits) {}
	void function acquireUninterruptibly(numeric permits) {}
	boolean function tryAcquire(any permitsOrTimeout, any unit) {}
	void function release(numeric permits) {}
	numeric function availablePermits() {}
	numeric function drainPermits() {}
	boolean function isFair() {}
	boolean function hasQueuedThreads() {}
	numeric function getQueueLength() {}
}
