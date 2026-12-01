//go:build wasip1

package main

const pprofEnv = "CLIF_PPROF"

func isSupervisorProcess() bool { return false }

func startPprofServer(string) (string, func()) { return "", func() {} }
