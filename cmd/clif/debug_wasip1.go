//go:build wasip1

package main

import (
	"fmt"
	"os"
)

// cmdDebug needs a TCP connection to the server's JVM, which the wasip1
// build cannot open.
func cmdDebug([]string) {
	fmt.Fprintln(os.Stderr, "clif debug is not supported in the wasip1 build")
	os.Exit(1)
}
