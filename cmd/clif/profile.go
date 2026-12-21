package main

import (
	"fmt"
	"os"
	"runtime"
	"runtime/pprof"
	"runtime/trace"

	cflog "github.com/cfmleditor/clif/internal/log"
)

// stopProfiling ends what startProfiling started, once however often it is
// called.
var stopProfiling = func() {}

// exit is os.Exit for a run that did its work and has a status to report:
// findings, a file that would not format, the server's own exit. os.Exit runs
// no deferred call, so a profiled clif lint that found anything left an empty
// CPU profile and no heap profile.
func exit(code int) {
	stopProfiling()
	os.Exit(code)
}

// startProfiling writes a CPU profile to CLIF_CPUPROFILE, a heap profile to
// CLIF_MEMPROFILE and an execution trace to CLIF_TRACE when they are set, and
// starts a localhost net/http/pprof endpoint when CLIF_PPROF is set, so a
// server or subcommand can be profiled against a real workspace without a
// separate build. A trace is what shows time a CPU profile cannot: workers
// waiting on a lock or a system call (`go tool trace -pprof=sync|syscall|sched`).
// The returned function stops the pprof listener, CPU profile and trace and
// writes the heap profile.
func startProfiling() func() {
	cpuPath := cflog.Getenv("CLIF_CPUPROFILE", "CFMLEDITOR_CPUPROFILE")
	memPath := cflog.Getenv("CLIF_MEMPROFILE", "CFMLEDITOR_MEMPROFILE")

	var stopPprof func()
	if !isSupervisorProcess() {
		_, stopPprof = startPprofServer(os.Getenv(pprofEnv))
	}

	var cpu, tr *os.File

	if path := os.Getenv("CLIF_TRACE"); path != "" {
		f, err := os.Create(path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "trace: %v\n", err)
		} else if err := trace.Start(f); err != nil {
			fmt.Fprintf(os.Stderr, "trace: %v\n", err)

			_ = f.Close()
		} else {
			tr = f
		}
	}

	if cpuPath != "" {
		f, err := os.Create(cpuPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "cpu profile: %v\n", err)
		} else if err := pprof.StartCPUProfile(f); err != nil {
			fmt.Fprintf(os.Stderr, "cpu profile: %v\n", err)

			_ = f.Close()
		} else {
			cpu = f
		}
	}

	return func() {
		if stopPprof != nil {
			stopPprof()
		}

		if tr != nil {
			trace.Stop()

			_ = tr.Close()
		}

		if cpu != nil {
			pprof.StopCPUProfile()

			_ = cpu.Close()
		}

		if memPath == "" {
			return
		}

		f, err := os.Create(memPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "heap profile: %v\n", err)

			return
		}

		runtime.GC()

		if err := pprof.WriteHeapProfile(f); err != nil {
			fmt.Fprintf(os.Stderr, "heap profile: %v\n", err)
		}

		_ = f.Close()
	}
}
