# DI/1 factories created inside functions

Compared with `1867daa` across the [eight pinned checkouts](flow-gaps-522.md),
the confidence scan moves two calls from unresolved (465 to 463) to
inferred (354 to 356). All 819 strict findings and the existing inference
records are unchanged.

In FW/1, CombinedInterceptorsTest.cfc creates a framework.ioc factory
covering both tests/aop/interceptors and tests/aop/services.
Logger.init copies its LogService parameter to this.logService. The
service directory alias of services/Log.cfc matches that parameter, and
the model declares logMessage. The before and after calls receive
low-confidence suggestions. The scan roots show what the factory could
inject, but do not prove that this instance was created by that factory.

The issue518 fixture also has a Log.cfc, directly under issue518. That
directory does not provide a LogService alias. Its two calls stay unresolved.
Both declarations remain visible for all four calls.
