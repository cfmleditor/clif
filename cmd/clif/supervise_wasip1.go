//go:build wasip1

package main

// serveLanguage runs the language server: wasm cannot start a child process
// to supervise it.
func serveLanguage() { runServer() }

// reloadRequests offers no restart: nothing supervises a wasm server.
func reloadRequests(func() bool) (func() bool, <-chan struct{}) { return nil, nil }
