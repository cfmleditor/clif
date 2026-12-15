// Stub for java.util.concurrent.ScheduledExecutorService
component extends="java.util.concurrent.ExecutorService" {
	any function schedule(required any command, required numeric delay, required any unit) {}
	any function scheduleAtFixedRate(required any command, required numeric initialDelay, required numeric period, required any unit) {}
	any function scheduleWithFixedDelay(required any command, required numeric initialDelay, required numeric delay, required any unit) {}
}
