//go:build wasip1

package main

import "encoding/json"

// The debug tool needs TCP connections to the server, which the wasip1 build
// cannot open, so it is never offered there.
func newMCPDebug(string) (func(json.RawMessage) (any, error), func()) { return nil, func() {} }
