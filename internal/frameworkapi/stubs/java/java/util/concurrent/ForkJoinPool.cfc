// Stub for java.util.concurrent.ForkJoinPool
component extends="java.util.concurrent.ExecutorService" {
	java.util.concurrent.ForkJoinPool function init(numeric parallelism) {}
	java.util.concurrent.ForkJoinPool function commonPool() {}
	numeric function getCommonPoolParallelism() {}
	numeric function getParallelism() {}
	numeric function getPoolSize() {}
	numeric function getActiveThreadCount() {}
	numeric function getRunningThreadCount() {}
	numeric function getQueuedSubmissionCount() {}
	numeric function getQueuedTaskCount() {}
	boolean function isQuiescent() {}
}
