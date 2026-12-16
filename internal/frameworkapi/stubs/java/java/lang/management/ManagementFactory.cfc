// Stub for java.lang.management.ManagementFactory
component {
	any function getRuntimeMXBean() {}
	any function getMemoryMXBean() {}
	java.lang.management.ThreadMXBean function getThreadMXBean() {}
	any function getOperatingSystemMXBean() {}
	any function getClassLoadingMXBean() {}
	any function getCompilationMXBean() {}
	array function getGarbageCollectorMXBeans() {}
	array function getMemoryPoolMXBeans() {}
	array function getMemoryManagerMXBeans() {}
	any function getPlatformMBeanServer() {}
}
