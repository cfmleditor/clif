// Stub for java.util.Scanner
component {
	java.util.Scanner function init(required any source, string charsetName) {}
	java.util.Scanner function useDelimiter(required any pattern) {}
	java.util.Scanner function useLocale(required any locale) {}
	boolean function hasNext(any pattern) {}
	boolean function hasNextLine() {}
	boolean function hasNextInt(numeric radix) {}
	boolean function hasNextLong(numeric radix) {}
	boolean function hasNextDouble() {}
	boolean function hasNextBoolean() {}
	string function next(any pattern) {}
	string function nextLine() {}
	numeric function nextInt(numeric radix) {}
	numeric function nextLong(numeric radix) {}
	numeric function nextDouble() {}
	boolean function nextBoolean() {}
	string function findInLine(required any pattern) {}
	void function close() {}
}
