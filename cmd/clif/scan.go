package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/cfmleditor/clif/internal/language"
	"github.com/cfmleditor/clif/internal/lex"
	cflog "github.com/cfmleditor/clif/internal/log"
	cfpath "github.com/cfmleditor/clif/internal/path"
	"github.com/cfmleditor/clif/internal/vfs"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

func cmdScan(args []string) {
	var (
		outPath string
		format  string
		paths   []string
	)

	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "--out":
			if i+1 >= len(args) {
				fatalf("--out needs a value\n\n%s", scanUsage)
			}

			i++
			outPath = args[i]
		case "--format":
			if i+1 >= len(args) {
				fatalf("--format needs a value\n\n%s", scanUsage)
			}

			i++
			format = args[i]
		case "--json":
			format = "json"
		default:
			paths = append(paths, positional(a, scanUsage))
		}
	}

	if len(paths) == 0 {
		fmt.Fprint(os.Stderr, scanUsage)
		os.Exit(1)
	}

	if format == "" {
		format = defaultScanFormat(outPath)
	}

	switch format {
	case "text", "md", "markdown", "json":
	default:
		fatalf("unknown format %q (want text, md or json)\n", format)
	}

	var files []string

	var walkErrs int

	for _, arg := range paths {
		info, err := os.Stat(arg)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %s: %v\n", arg, err)
			os.Exit(1)
		}

		if info.IsDir() {
			collected, werr := cfpath.CollectWithErrors(vfs.OS{}, []string{arg}, cfpath.IsCFMLFile)
			if werr != nil {
				if joined, ok := werr.(interface{ Unwrap() []error }); ok {
					for _, e := range joined.Unwrap() {
						walkErrs++

						fmt.Fprintf(os.Stderr, "  skip %v\n", e)
					}
				} else {
					walkErrs++

					fmt.Fprintf(os.Stderr, "  skip %v\n", werr)
				}
			}

			files = append(files, collected...)
		} else {
			files = append(files, arg)
		}
	}

	if len(files) == 0 {
		if walkErrs > 0 {
			fatalf("no CFML files found (%d walk errors)\n", walkErrs)
		}

		fmt.Fprintf(os.Stderr, "no CFML files found\n")
		os.Exit(1)
	}

	slices.Sort(files)

	errs, unread := scanFiles(files, os.Stderr)
	scanned := len(files) - unread

	if err := writeScanOutput(outPath, format, errs, scanned); err != nil {
		fatalf("%v\n", err)
	}

	if outPath != "" {
		fmt.Fprintf(os.Stderr, "Wrote %s (%d parse errors in %d files)\n", outPath, len(errs), scanned)
	}

	if unread+walkErrs > 0 {
		fatalf("not everything was scanned: %d of %d files/directories could not be read\n", unread+walkErrs, len(files)+walkErrs)
	}
}

func writeScanOutput(outPath, format string, errs []scanError, scanned int) (retErr error) {
	out := os.Stdout

	if outPath != "" {
		file, err := os.Create(outPath)
		if err != nil {
			return fmt.Errorf("creating %s: %w", outPath, err)
		}

		defer func() {
			if cerr := file.Close(); cerr != nil && retErr == nil {
				retErr = fmt.Errorf("closing %s: %w", outPath, cerr)
			}
		}()

		out = file
	}

	w := bufio.NewWriter(out)

	var err error

	switch format {
	case "json":
		err = writeScanJSON(w, errs, scanned)
	case "md", "markdown":
		err = writeScanMarkdown(w, errs, scanned)
	default:
		err = writeScanText(w, errs, scanned)
	}

	if err != nil {
		return err
	}

	if err := w.Flush(); err != nil {
		return fmt.Errorf("writing output: %w", err)
	}

	return nil
}

// scanFiles reads and parses files in parallel across a bounded worker pool,
// returning errors in the exact input order of files, and how many files could
// not be read.
func scanFiles(files []string, stderr io.Writer) (errs []scanError, unread int) {
	n := len(files)
	if n == 0 {
		return nil, 0
	}

	perFile := make([][]scanError, n)
	readErrs := make([]error, n)

	workers := min(runtime.GOMAXPROCS(0), n)
	if workers <= 1 {
		for i, f := range files {
			content, err := vfs.ReadRegular(f)
			if err != nil {
				readErrs[i] = err

				continue
			}

			perFile[i] = parseErrors(f, content)
		}
	} else {
		var (
			next atomic.Int64
			wg   sync.WaitGroup
		)

		wg.Add(workers)

		for range workers {
			go func() {
				defer wg.Done()

				for {
					idx := int(next.Add(1) - 1)
					if idx >= n {
						return
					}

					f := files[idx]

					content, err := vfs.ReadRegular(f)
					if err != nil {
						readErrs[idx] = err

						continue
					}

					if r := cflog.Guard(nil, "parse scan panic", func() { perFile[idx] = parseErrors(f, content) }, cflog.String("file", f)); r != nil {
						// Not a clean file: nothing was checked.
						perFile[idx] = []scanError{{file: f, lang: "cfml", line: 1, col: 1, message: fmt.Sprintf("not parsed: internal error: %v", r)}}
					}
				}
			}()
		}

		wg.Wait()
	}

	for i, f := range files {
		if readErrs[i] != nil {
			unread++

			_, _ = fmt.Fprintf(stderr, "  skip %s: %v\n", f, readErrs[i])

			continue
		}

		errs = append(errs, perFile[i]...)
	}

	return errs, unread
}

func defaultScanFormat(outPath string) string {
	switch strings.ToLower(filepath.Ext(outPath)) {
	case ".md", ".markdown":
		return "md"
	case ".json":
		return "json"
	default:
		return "text"
	}
}

func writeScanText(w io.Writer, errs []scanError, scanned int) error {
	for i := range errs {
		if _, err := fmt.Fprintln(w, errs[i].String()); err != nil {
			return err
		}
	}

	if len(errs) == 0 {
		_, err := fmt.Fprintf(w, "No parse errors found in %d files.\n", scanned)

		return err
	}

	return nil
}

func writeScanJSON(w io.Writer, errs []scanError, scanned int) error {
	type jsonErr struct {
		File    string `json:"file"`
		Line    int    `json:"line"`
		Col     int    `json:"col"`
		Lang    string `json:"lang"`
		Message string `json:"message"`
		Source  string `json:"source,omitempty"`
	}

	failed := map[string]struct{}{}
	out := make([]jsonErr, 0, len(errs))

	for i := range errs {
		e := &errs[i]
		failed[e.file] = struct{}{}
		out = append(out, jsonErr{
			File:    filepath.ToSlash(e.file),
			Line:    e.line,
			Col:     e.col,
			Lang:    e.lang,
			Message: e.message,
			Source:  e.source,
		})
	}

	return writeJSON(w, map[string]any{
		"scanned":     scanned,
		"failedFiles": len(failed),
		"errors":      out,
	})
}

func writeScanMarkdown(w io.Writer, errs []scanError, scanned int) error {
	var b strings.Builder
	b.WriteString("# Parse Errors\n\n")

	if len(errs) == 0 {
		fmt.Fprintf(&b, "No parse errors found in %d files.\n", scanned)
		_, err := io.WriteString(w, b.String())

		return err
	}

	type fileGroup struct {
		file  string
		items []*scanError
	}

	var groups []fileGroup

	groupIdx := map[string]int{}

	for i := range errs {
		e := &errs[i]
		key := filepath.ToSlash(e.file)

		idx, ok := groupIdx[key]
		if !ok {
			idx = len(groups)
			groupIdx[key] = idx
			groups = append(groups, fileGroup{file: key})
		}

		groups[idx].items = append(groups[idx].items, e)
	}

	fmt.Fprintf(&b, "Scanned %d files: %d parse error(s) in %d file(s).\n", scanned, len(errs), len(groups))

	for _, g := range groups {
		fmt.Fprintf(&b, "\n## `%s` (%d)\n\n", g.file, len(g.items))

		for _, it := range g.items {
			msg := strings.Join(strings.Fields(it.message), " ")
			fmt.Fprintf(&b, "- `%s:%d:%d` — [%s] %s\n", g.file, it.line, it.col, it.lang, msg)

			if it.source != "" {
				fence := "```"
				if strings.Contains(it.source, "```") {
					fence = "````"
				}

				fmt.Fprintf(&b, "  %scfml\n  %s\n  %s\n", fence, it.source, fence)
			}
		}
	}

	_, err := io.WriteString(w, b.String())

	return err
}

// scanError is one place the grammar could not parse.
type scanError struct {
	file    string
	lang    string // cfml, cfscript, or an injected language
	message string // "missing X" or `parse error near "..."`
	source  string // trimmed source line where the error begins
	line    int    // 1-based
	col     int    // 1-based
}

func (e *scanError) String() string {
	return fmt.Sprintf("%s:%d:%d: [%s] %s", e.file, e.line, e.col, e.lang, e.message)
}

// parseErrors parses content with the grammar its extension calls for, and
// the languages injected into it, and returns every error node, in document
// order. A binary file has none. clif scan prints them; clif check counts them.
func parseErrors(file string, content []byte) []scanError {
	content, isText := cfpath.AsText(content)
	if !isText {
		return nil
	}

	// Determine initial grammar by extension (matching zed-cfml config)
	grammar, label := language.CFML, "cfml"
	if strings.EqualFold(filepath.Ext(file), ".cfs") {
		grammar, label = language.CFScript, "cfscript"
	}

	tree := language.Parse(grammar, content, nil)
	if tree == nil {
		// Not a clean file: nothing was checked, and `clif check` passed it.
		return []scanError{{
			file: file, lang: label, line: 1, col: 1,
			message: "not parsed: it takes too long, or has too many unclosed comments",
		}}
	}

	defer tree.Close()

	var out []scanError

	text := &scanText{src: content}

	if tree.RootNode().HasError() {
		out = collectErrorNodes(out, file, label, tree.RootNode(), text, 0)
	}

	// Scan injection languages based on injections.scm rules
	out = scanInjections(out, file, tree, text)

	return withStrayControlHint(out, content)
}

// withStrayControlHint adds to each error where the file's first stray
// control character is (lex.StrayControlHint), when it has one: a NUL in a
// JavaScript string fails the whole <script> holding it, and the error is
// reported at the tag, often far above the byte. The file is read for one
// only when it has errors to report.
func withStrayControlHint(errs []scanError, content []byte) []scanError {
	if len(errs) == 0 {
		return errs
	}

	if hint := lex.StrayControlHint(content); hint != "" {
		for i := range errs {
			errs[i].message += "; " + hint
		}
	}

	return errs
}

// scanText is a file being scanned, with where its lines start, found when an
// error is first reported.
type scanText struct {
	src    []byte
	starts []int
}

// place is the 1-based line and column of byte offset at, the column in UTF-16
// units as an editor counts it, and the text of that line.
func (t *scanText) place(at int) (line, col int, source string) {
	if t.starts == nil {
		t.starts = buildLineStarts(t.src)
	}

	row, found := slices.BinarySearch(t.starts, at)
	if !found {
		row--
	}

	return row + 1, lex.UTF16Len(string(t.src[t.starts[row]:at])) + 1, lineAtStarts(t.src, t.starts, row)
}

// collectErrorNodes appends every error or missing node under n, stopping at
// the first in each branch. base is where in the file the text n was parsed
// from starts, for an injected language parsed on its own. The count it returns
// is what tells clif scan "clean" from "reported problems": the one it once kept
// was never incremented, so it printed each error and then "No parse errors
// found".
func collectErrorNodes(out []scanError, file, lang string, n *sitter.Node, text *scanText, base uint) []scanError {
	if !n.HasError() {
		return out
	}

	if n.IsError() || n.IsMissing() {
		span := text.src[base+n.StartByte() : base+n.EndByte()]

		snippet := string(span[:min(50, len(span))])
		if len(span) > 50 {
			snippet += "..."
		}

		snippet = strings.ReplaceAll(snippet, "\n", "\\n")

		msg := fmt.Sprintf("parse error near %q", snippet)
		if n.IsMissing() {
			msg = "missing " + n.Kind()
		}

		line, col, source := text.place(int(base + n.StartByte()))

		return append(out, scanError{
			file:    file,
			lang:    lang,
			message: msg,
			source:  source,
			line:    line,
			col:     col,
		})
	}

	for i := range n.ChildCount() {
		out = collectErrorNodes(out, file, lang, n.Child(i), text, base)
	}

	return out
}

func buildLineStarts(src []byte) []int {
	starts := make([]int, 1, bytes.Count(src, []byte{'\n'})+1)

	for pos := 0; pos < len(src); {
		rel := bytes.IndexByte(src[pos:], '\n')
		if rel < 0 {
			break
		}

		pos += rel + 1
		starts = append(starts, pos)
	}

	return starts
}

func lineAtStarts(src []byte, starts []int, row int) string {
	if row >= len(starts) {
		return ""
	}

	start := starts[row]
	end := len(src)

	if row+1 < len(starts) {
		end = starts[row+1] - 1
	}

	return strings.TrimSpace(strings.TrimSuffix(string(src[start:end]), "\r"))
}

func scanInjections(out []scanError, file string, tree *sitter.Tree, text *scanText) []scanError {
	for _, inj := range language.FindInjections(tree, text.src) {
		grammar := language.GrammarForLanguage(inj.Language)
		if grammar < 0 {
			continue
		}

		content := text.src[inj.Node.StartByte():inj.Node.EndByte()]

		injTree := language.Parse(grammar, content, nil)
		if injTree == nil {
			line, col, source := text.place(int(inj.Node.StartByte()))
			out = append(out, scanError{
				file:    file,
				lang:    inj.Language,
				line:    line,
				col:     col,
				message: "failed to parse " + inj.Language + " injection",
				source:  source,
			})

			continue
		}

		if injTree.RootNode().HasError() {
			out = collectErrorNodes(out, file, inj.Language, injTree.RootNode(), text, inj.Node.StartByte())
		}

		injTree.Close()
	}

	return out
}
