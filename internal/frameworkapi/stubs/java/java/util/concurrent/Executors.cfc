// Stub for java.util.concurrent.Executors
component {
	java.util.concurrent.ExecutorService function newFixedThreadPool(required numeric nThreads, any threadFactory) {}
	java.util.concurrent.ExecutorService function newCachedThreadPool(any threadFactory) {}
	java.util.concurrent.ExecutorService function newSingleThreadExecutor(any threadFactory) {}
	java.util.concurrent.ExecutorService function newWorkStealingPool(numeric parallelism) {}
	java.util.concurrent.ExecutorService function newVirtualThreadPerTaskExecutor() {}
	java.util.concurrent.ScheduledExecutorService function newScheduledThreadPool(required numeric corePoolSize, any threadFactory) {}
	java.util.concurrent.ScheduledExecutorService function newSingleThreadScheduledExecutor(any threadFactory) {}
	any function defaultThreadFactory() {}
	any function callable(required any task, any result) {}
}
