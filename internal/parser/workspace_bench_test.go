package parser

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"go.lsp.dev/uri"
)

func TestBenchWorkspaceParse(t *testing.T) {
	// A timing run over a whole workspace, not a check: under -race it takes
	// longer than go test's ten-minute limit, which made `make check` fail.
	if testing.Short() {
		t.Skip("whole-workspace timing; run without -short")
	}

	// CLIF_BENCH_WORKSPACE names the directory of CFML to time.
	root := os.Getenv("CLIF_BENCH_WORKSPACE")
	if root == "" {
		t.Skip("set CLIF_BENCH_WORKSPACE to a directory of CFML to time")
	}

	if _, err := os.Stat(root); err != nil {
		t.Skip("CLIF_BENCH_WORKSPACE not found")
	}

	resolvers := []Resolver{
		{Match: `getService("$1")`, Resolve: "packages.$1.service", Prefix: "getService"},
	}

	var files []string

	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			switch filepath.Ext(path) {
			case ".cfc", ".cfm", ".cfml", ".cfs":
				files = append(files, path)
			}
		}

		return nil
	})

	fmt.Printf("Files: %d\n", len(files))

	start := time.Now()

	var totalFuncs, totalRefs, totalLinks int

	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}

		pr := ParseWithOptions(uri.URI("file://"+f), string(data), &ParseOptions{
			Resolvers:    resolvers,
			ExtractLinks: true,
		})

		totalFuncs += len(pr.Funcs)
		totalRefs += len(pr.ComponentRefs)
		totalLinks += len(pr.Links)
	}

	dur := time.Since(start)
	fmt.Printf("Duration: %v\n", dur)
	fmt.Printf("Per file: %v\n", dur/time.Duration(len(files)))
	fmt.Printf("Functions: %d\n", totalFuncs)
	fmt.Printf("Refs: %d\n", totalRefs)
	fmt.Printf("Links: %d\n", totalLinks)

	// Full parse with ExtractCalls
	start = time.Now()

	var totalCalls int

	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}

		pr := ParseWithOptions(uri.URI("file://"+f), string(data), &ParseOptions{
			Resolvers:    resolvers,
			ExtractLinks: true,
			ExtractCalls: true,
		})

		totalCalls += len(pr.Calls)
		for _, c := range pr.funcCallsMap {
			totalCalls += len(c)
		}
	}

	callsDur := time.Since(start)

	fmt.Printf("\nWith ExtractCalls:\n")
	fmt.Printf("Duration: %v\n", callsDur)
	fmt.Printf("Per file: %v\n", callsDur/time.Duration(len(files)))
	fmt.Printf("Calls: %d\n", totalCalls)

	// Shallow scan (signatures only — used by workspace indexer)
	start = time.Now()

	var shallowFuncs int

	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}

		pr := ParseWithOptions(uri.URI("file://"+f), string(data), &ParseOptions{
			Shallow: true,
		})

		shallowFuncs += len(pr.Funcs)
	}

	shallowDur := time.Since(start)

	fmt.Printf("\nShallow scan:\n")
	fmt.Printf("Duration: %v\n", shallowDur)
	fmt.Printf("Per file: %v\n", shallowDur/time.Duration(len(files)))
	fmt.Printf("Functions: %d\n", shallowFuncs)
}
