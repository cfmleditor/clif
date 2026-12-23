package cflint

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"sync"

	"github.com/cfmleditor/clif/internal/lint/report"
	"github.com/cfmleditor/clif/internal/vfs"
)

// rawReport is CFLint's JSON report, keeping each issue's JSON.
type rawReport struct {
	Version string            `json:"version"`
	Issues  []json.RawMessage `json:"issues"`
	Counts  struct {
		TotalFiles int `json:"totalFiles"`
		TotalLines int `json:"totalLines"`
	} `json:"counts"`
}

// Lint runs CFLint over files from disk, several to a process and a few
// processes at once, as ScanFiles does.
func (r *Runner) Lint(ctx context.Context, files []string) (*report.Run, error) {
	batchable, withComma := splitBatchFiles(files)

	var (
		jobs  [][]string
		stdin [][]byte
	)

	for start := 0; start < len(batchable); start += filesPerRun {
		batch := batchable[start:min(start+filesPerRun, len(batchable))]
		jobs = append(jobs, []string{"-file", strings.Join(batch, ",")})
		stdin = append(stdin, nil)
	}

	for _, f := range withComma {
		content, err := vfs.ReadRegular(f)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", f, err)
		}

		jobs = append(jobs, []string{"-stdin", safeFileArg(f)})
		stdin = append(stdin, content)
	}

	return r.lintJobs(ctx, jobs, stdin)
}

// LintContent runs CFLint over each source's content, one process each, since
// CFLint reads only one file from stdin.
func (r *Runner) LintContent(ctx context.Context, sources []report.Source) (*report.Run, error) {
	jobs := make([][]string, 0, len(sources))
	stdin := make([][]byte, 0, len(sources))

	for i := range sources {
		jobs = append(jobs, []string{"-stdin", safeFileArg(sources[i].Path)})
		stdin = append(stdin, sources[i].Content)
	}

	return r.lintJobs(ctx, jobs, stdin)
}

func (r *Runner) lintJobs(ctx context.Context, jobs [][]string, stdin [][]byte) (*report.Run, error) {
	run := &report.Run{}

	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		firstErr error
	)

	sem := make(chan struct{}, 4)

	for i, args := range jobs {
		wg.Add(1)

		sem <- struct{}{}

		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			defer recoverInto(&mu, func(err error) {
				if firstErr == nil {
					firstErr = err
				}
			}, "cflint lint")

			var in []byte
			if stdin != nil {
				in = stdin[i]
			}

			raw, err := r.runRaw(ctx, in, append(args, "-json", "-stdout", "-q")...)

			mu.Lock()
			defer mu.Unlock()

			if err == nil {
				err = addReport(run, raw, r.minRank)
			}

			if err != nil && firstErr == nil {
				firstErr = err
			}
		}()
	}

	wg.Wait()

	if firstErr == nil {
		firstErr = ctx.Err()
	}

	if firstErr != nil {
		return nil, firstErr
	}

	run.Sort()

	return run, nil
}

// addReport merges one CFLint report into the run, dropping issues under
// minRank.
func addReport(run *report.Run, raw *rawReport, minRank int) error {
	if run.Version == "" {
		run.Version = raw.Version
	}

	run.TotalFiles += raw.Counts.TotalFiles
	run.TotalLines += raw.Counts.TotalLines

	for _, js := range raw.Issues {
		var issue report.Issue
		if err := json.Unmarshal(js, &issue); err != nil {
			return fmt.Errorf("parsing a cflint issue: %w", err)
		}

		if !report.MeetsFloor(issue.Severity, minRank) {
			continue
		}

		run.Issues = append(run.Issues, report.RunIssue{Issue: issue, Raw: js})
	}

	return nil
}

// runRaw runs the binary with args, feeding it stdin when there is any, and
// decodes its JSON report keeping each issue's JSON.
func (r *Runner) runRaw(ctx context.Context, stdin []byte, args ...string) (*rawReport, error) {
	cmd := exec.CommandContext(ctx, r.binPath, args...) //nolint:gosec // the CFLint binary this package downloaded, with paths and fixed flags

	if stdin != nil {
		cmd.Stdin = strings.NewReader(string(stdin))
	}

	var stderr strings.Builder

	cmd.Stderr = &stderr

	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return nil, fmt.Errorf("cflint failed: %w; stderr: %s", err, stderr.String())
	}

	var raw rawReport
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, fmt.Errorf("parsing cflint output: %w\nstdout: %s\nstderr: %s", err, string(out), stderr.String())
	}

	return &raw, nil
}
