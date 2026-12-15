// Stub for java.util.Optional
component {
	java.util.Optional function empty() {}
	java.util.Optional function of(required any value) {}
	java.util.Optional function ofNullable(any value) {}
	any function get() {}
	boolean function isPresent() {}
	boolean function isEmpty() {}
	void function ifPresent(required any action) {}
	void function ifPresentOrElse(required any action, required any emptyAction) {}
	java.util.Optional function filter(required any predicate) {}
	java.util.Optional function map(required any mapper) {}
	java.util.Optional function flatMap(required any mapper) {}
	java.util.Optional function or(required any supplier) {}
	any function orElse(any other) {}
	any function orElseGet(required any supplier) {}
	any function orElseThrow(any exceptionSupplier) {}
	string function toString() {}
}
