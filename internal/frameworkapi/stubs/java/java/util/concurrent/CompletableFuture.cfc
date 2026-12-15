// Stub for java.util.concurrent.CompletableFuture
component {
	java.util.concurrent.CompletableFuture function init() {}
	java.util.concurrent.CompletableFuture function completedFuture(required any value) {}
	java.util.concurrent.CompletableFuture function supplyAsync(required any supplier, any executor) {}
	java.util.concurrent.CompletableFuture function runAsync(required any runnable, any executor) {}
	java.util.concurrent.CompletableFuture function allOf(any cfs) {}
	java.util.concurrent.CompletableFuture function anyOf(any cfs) {}
	java.util.concurrent.CompletableFuture function thenApply(required any fn) {}
	java.util.concurrent.CompletableFuture function thenApplyAsync(required any fn, any executor) {}
	java.util.concurrent.CompletableFuture function thenAccept(required any action) {}
	java.util.concurrent.CompletableFuture function thenRun(required any action) {}
	java.util.concurrent.CompletableFuture function thenCompose(required any fn) {}
	java.util.concurrent.CompletableFuture function thenCombine(required any other, required any fn) {}
	java.util.concurrent.CompletableFuture function exceptionally(required any fn) {}
	java.util.concurrent.CompletableFuture function handle(required any fn) {}
	java.util.concurrent.CompletableFuture function whenComplete(required any action) {}
	java.util.concurrent.CompletableFuture function orTimeout(required numeric timeout, required any unit) {}
	any function get(numeric timeout, any unit) {}
	any function getNow(required any valueIfAbsent) {}
	any function join() {}
	boolean function complete(required any value) {}
	boolean function completeExceptionally(required any ex) {}
	boolean function cancel(required boolean mayInterruptIfRunning) {}
	boolean function isDone() {}
	boolean function isCancelled() {}
	boolean function isCompletedExceptionally() {}
}
