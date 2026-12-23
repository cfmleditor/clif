# Performance gaps: costs identified and not acted on

Costs found while profiling the per-keystroke and batch-analysis paths. Sections
2, 3, 6, 7, 8, 17 and 18 are done and record their measurements. Section 4 is settled as not
worth doing without a real-workspace profile; the remaining follow-ups are
called out in sections 3, 5, 7, 8 and 16.

The parse, folding and collection-pass work of November 2026, what has not been
checked against a real corpus, and what to try once there is one, is in
[PERFORMANCE-CORPUS-FOLLOWUPS.md](PERFORMANCE-CORPUS-FOLLOWUPS.md).

This file exists so they are not rediscovered from scratch, and so the reasons
are on record rather than remembered. Every number below is measured, and the
method is in section 1 — including the mistake that made one of them look
eighty times smaller than it is.

## 1. Method, and why the earlier numbers were wrong

Measured on a synthetic index of 5,000 files declaring 8 methods each — 40,000
definitions — built by `benchLoadedServer` in
`internal/server/perf_bench_test.go`. Each figure is the minimum of several
runs of a single benchmark run **on its own**; see the contamination note in
`.ai/docs/guide/verification.md` for why that matters.

**The handler is not the request.** A handler benchmark measures the answer
being computed and not the answer being sent, and for these two the sending is
almost all of it:

| | handler | marshal | handler's share |
|---|---:|---:|---:|
| `workspace/symbol`, query `method3` | 0.24ms | 3.02ms | 7% |
| `workspace/symbol`, query `m` | 1.6ms | 24.4ms | 6% |
| `textDocument/completion` | 0.002ms | 0.63ms | 0.3% |

`BenchmarkWorkspaceSymbol` measures only the handler, which is how the
`workspace/symbol` cost below was first recorded as 296µs when the request
costs 3.3ms. `BenchmarkWorkspaceSymbolWithMarshal` now measures it end to end,
next to the `BenchmarkCompletionWithMarshal` that already did.

The consequence for anything on this page: **the only way to make these
requests cheaper is to send fewer bytes.** Work saved inside the handler is
rounding error against the encode.

Two smaller notes from the same measurements:

- The wire already uses `encoding/json/v2` — `go.lsp.dev/jsonrpc2`'s default
  codec. There is no encoder swap left to make. On this payload v2 is in fact
  *slower* than v1 (748µs against 625µs for the completion list), so the
  benchmarks, which marshal with v1, understate the real cost slightly rather
  than overstating it.
- The completion payload has no redundant fields to drop. `sortText` carries a
  sort-priority prefix (`8abs`), so it is not the label; `insertText` is a
  snippet (`abs(${1:number})`), so it is not the label either; `filterText` is
  already omitted on every item. There is no free saving here — only the two
  fields in section 3.

**Synthetic-index caveat.** Every definition in the bench index is named
`method0`–`method7`, so the query `m` matches all 40,000. A real workspace has
varied names and a one-character query would match some fraction of them. The
shape is what carries over, not the multiplier: matching is a case-folded
*substring* test over every distinct name, so short queries match a large share
of a real workspace too, and short queries are the ones always sent.

## 2. `workspace/symbol` bounds transient short-query results — done

Done with a 1,000-result bound for zero-, one- and two-character queries. Those
are transient prefixes sent on the way to a specific search; queries of three
or more characters remain complete. Before applying the bound, candidates are
ranked by exact match, prefix match, name, URI and line. A bounded max-heap
retains the best 1,000 without sorting the complete match set, so results do
not depend on parallel indexing order.

Measured end to end on `BenchmarkWorkspaceSymbolWithMarshal/query_m`, three
runs before and after:

| | symbols | JSON | time/op | allocated/op | allocations/op |
|---|---:|---:|---:|---:|---:|
| unbounded | 40,000 | 6,211,121 B | 32.0–32.6 ms | 11.3–13.3 MB | 40,010–40,013 |
| bounded | 1,000 | 155,279 B | 5.5–5.9 ms | 600–607 KB | 1,009 |

That is a 97.5% payload reduction, about 5.8x lower end-to-end latency and
about 95% less allocation in the synthetic worst case. The remaining text in
this section records the design analysis that led to the bound.

The earlier measurements are kept in full for comparison.

`handleWorkspaceSymbol` (`internal/server/symbol.go`) turns every matching
definition into a `protocol.SymbolInformation` and returns all of them. The
picker issues a request per keystroke, and the first keystrokes are the short
queries that match the most:

| query | matches | JSON | total |
|---|---:|---:|---:|
| `m` | 40,000 | 6.2MB | **26ms** |
| `me` | 40,000 | 6.2MB | 26ms |
| `method` | 40,000 | 6.2MB | 26ms |
| `method3` | 5,000 | 776KB | 3.3ms |
| `zzz` | 0 | 2 B | 0.003ms |

A symbol is 151 bytes on the wire:

```json
{"name":"method3","kind":12,"location":{"uri":"file:///ws/pkg0/File0.cfc",
 "range":{"start":{"line":25,"character":0},"end":{"line":25,"character":0}}}}
```

### Options

**(a) Cap the result count.** The standard answer — gopls caps at 100 by
default (`symbolLimit`), rust-analyzer at 128 for inexact queries. Measured
against the same index:

| cap | matches sent | JSON | marshal |
|---|---:|---:|---:|
| none | 40,000 | 6.2MB | 24.4ms |
| 1,000 | 1,000 | 154KB | 0.60ms |
| 100 | 100 | 15KB | 0.06ms |

A cap of 100 is roughly **13x** on the `method3` query and **400x** on `m`.

The cost is real: a symbol past the cap cannot be found, and with an arbitrary
cut there is no reason the ones kept are the ones wanted. If this is done, the
cap should be applied to a *ranked* set — the same `cfpath.URIDistance` and
lowest-URI ordering `LookupPreferred` and `definition.go` already use — so the
survivors are the near ones rather than whichever bucket the parallel scan
filled first. Ranking 40,000 entries costs something, but far less than
encoding them.

**(b) LSP 3.17 `WorkspaceSymbol` with a URI-only location — done.** Gated on
the client advertising `"location.range"` in
`workspace.symbol.resolveSupport.properties` at `initialize`,
`workspace/symbol` omits per-symbol ranges (`LocationUriOnly`) and advertises
`workspaceSymbolProvider: {"resolveProvider": true}`, while
`workspaceSymbol/resolve` fills in the exact declaration range from the index
when the user selects a match. Clients without `resolveSupport` keep full
`SymbolInformation` responses unchanged.

Measured end to end on `BenchmarkWorkspaceSymbolWithMarshal` (Apple M1 Pro,
5,000 files / 40,000 definitions, two runs):

| query | mode | symbols | JSON | time/op | allocated/op | allocations/op |
|---|---|---:|---:|---:|---:|---:|
| `m` | full | 1,000 | 155,279 B | 3.25–3.28 ms | 287–291 KB | 1,016 |
| `m` | deferred | 1,000 | 79,279 B (-49%) | 2.98–3.23 ms | 224 KB (-23%) | 1,017 |
| `method3` | full | 5,000 | 776,391 B | 2.35–2.39 ms | 1,444–1,500 KB | 5,008–5,009 |
| `method3` | deferred | 5,000 | 396,391 B (-49%) | 1.35–1.36 ms (-43%) | 1,059–1,064 KB (-28%) | 5,008–5,009 |

Pre-allocating a contiguous `[]protocol.LocationUriOnly` backing slice keeps
deferred allocation counts identical to the full path while halving wire JSON
size and cutting 5,000-symbol end-to-end latency by 43%.

**(c) Require a minimum query length.** One or two characters return nothing
until the query is worth answering. Cheap, but it makes the picker feel broken
rather than fast.

### What to know before picking this up

The cost is real, the fix is known, and it is a priority call rather than a
technical one. Three things about the shape of it, so whoever gets to it is not
starting from the top:

- **A cap is the only option that touches the real cost, and it is not free.**
  It buys latency in a feature whose entire job is *finding things*, by making
  some things unfindable — and a symbol search that is fast and silently
  incomplete is a harder failure to notice than one that is slow, because the
  user cannot tell "no such symbol" from "past the cut". Ranking before the cut
  makes the survivors plausible rather than arbitrary, which is the difference
  between a defensible cap and a careless one, but it does not make the cut
  lossless. That is what makes the default a judgement rather than a constant:
  gopls settled on 100, rust-analyzer on 128, and the repo's convention would
  be a documented default with a config key over it.
- **The headline number is synthetic.** Every definition in the bench index is
  named `method0`–`method7`, so the query `m` matches all 40,000 and the 26ms
  is a worst case built to be one. A real workspace has varied names; the shape
  carries over (case-folded substring matching over every distinct name, so
  short queries match a large share) but the multiplier does not, and nobody
  has measured a real one. Measuring that first would say how urgent this
  actually is, and is much cheaper than building the cap.
- **The picker is used deliberately, not continuously**, which is the main
  reason this can wait while the parse and index paths could not. It is a
  per-keystroke cost inside a burst the user chose to start; those run while
  someone is simply typing code. A slow symbol search is felt once per search.

Option (b) — the LSP 3.17 `WorkspaceSymbol` with a URI-only location — is the
one piece with no downside to the user, and is the place to start if this is
picked up: it drops the range from every entry with no result lost. On its own
it halves a number that needs an order of magnitude, and it wants a client
advertising `workspace.symbol.resolveSupport` to be worth the handler, which
is why it is not a fix by itself.

## 3. Completion sends documentation and detail for every item — done

Done as option (a) below, gated on the client's `resolveSupport` as described
there (`internal/server/completion_resolve.go`). A client listing
`documentation` and `detail` there is sent the built-in and member-function
items without them, and `completionItem/resolve` fills them in for the item it
highlights; a client that does not is sent the full items, exactly as before.
Only those two lists are deferred: they are the only items carrying
documentation, and the only ones whose text can be found again from what comes
back on resolve.

Measured with `BenchmarkCompletionWithMarshal`, run alternately, three rounds:

| | JSON | handler + marshal | allocated |
|---|---:|---:|---:|
| `full` | 322KB | 840µs | 340KB |
| `deferred` | 144KB (−55%) | 510µs (−40%) | 157KB |

Option (c), `itemDefaults`, is also done: when the client advertises
`"insertTextFormat"` in `textDocument.completion.completionList.itemDefaults`,
built-in function items omit per-item `insertTextFormat: 2` and the
`CompletionList` hoists `itemDefaults: {"insertTextFormat": 2}` (while
copy-on-write guarding any plain-text item containing `$`, `}`, or `\`).

Measured with `BenchmarkCompletionWithMarshal` (Apple M1 Pro, two runs):

| | JSON | handler + marshal | allocated |
|---|---:|---:|---:|
| `full` | 306 KB | 446–452 µs | 322 KB |
| `deferred` | 128 KB (−58%) | 261–262 µs (−42%) | 140 KB |
| `deferred_defaults` | 108 KB (−65% vs full, −16% vs deferred) | 239–241 µs (−46% vs full, −9% vs deferred) | 124 KB |

What follows is the analysis as it stood before, kept for its reasoning.

A completion response is 977 items and 331KB, and the handler is 2µs of the
633µs it takes. Two fields are two thirds of the payload:

| variant | JSON | marshal |
|---|---:|---:|
| as sent today | 331KB | 633µs |
| without `documentation` | 218KB (−34%) | 446µs (−30%) |
| without `detail` | 264KB (−20%) | 519µs (−18%) |
| without either | **151KB (−54%)** | **351µs (−45%)** |

`documentation` averages 100 bytes an item and `detail` 57, and both are for
the *one* item the user eventually looks at.

### Options

**(a) `completionItem/resolve`.** Send the list without those two fields and
fill them in when the client asks about a highlighted item. This is what the
request exists for. It needs `completionProvider.resolveProvider: true`, a
`completionItem/resolve` handler, and enough in `CompletionItem.Data` to find
the item again.

It must be gated on the client's advertised
`textDocument.completion.completionItem.resolveSupport` — a client that does
not resolve would show a popup with no documentation at all, which is a
regression, not an optimisation. The server already reads client capabilities
in `handleInitialize` (see `clientWatchesFiles`), so the gate is cheap; the
handler is the work.

**(b) Defer only `documentation`, keep `detail`.** `detail` is the signature
line, shown inline in the popup list rather than in the expanded panel, so it
is the one a user reads without asking. Two thirds of the saving for a much
smaller behavioural change — but the same resolve machinery, so it is not
cheaper to build.

**(c) `CompletionList.itemDefaults` (LSP 3.17)** hoists fields shared by every
item out of the list. It covers `insertTextFormat`, which is `2` on every
snippet item — about 21KB, 6% — and does not cover `documentation` or
`detail`. Worth doing alongside (a), not instead of it.

Not done here because it is a feature with capability negotiation and a
resolve handler, not a tune-up, and because it is the second-largest item on
this page rather than the first.

## 4. `LookupPreferred` scans the name's bucket — measured, and not worth it

When a bare function name is not declared in the requesting file,
`nearestTo` (`internal/index/index.go`) calls `cfpath.URIDistance` against
every definition of that name to pick the closest. On a shared name across
5,000 files that is ~150µs, on hover, signature help and argument completion.

The only saving available is that the reference URI is fixed across the loop,
so the part of `URIDistance` that depends only on it — the backward scan to the
last separator, and the count of separators after it — can be computed once.
Prototyped and measured over 5,000 entries: **205µs to 168µs, −18.4%**, with
the prepared version agreeing with the current one on every URI.

That is under a fifth of a cost that is already a fraction of the parse it
accompanies, in exchange for a second implementation of a function whose
comment explains at length why its answer must be exactly what it is. A
smaller constant does not change the shape either — the minimum of N distances
needs all N.

Skipping the scan entirely would need the buckets indexed by directory, which
is the same few-megabytes-per-index trade rejected for the bucket search in
#101 and rejected again here for less benefit.

**Not worth doing.** Unlike sections 2 and 3, this one is closed rather than
deferred: if the 150µs ever matters, the answer is to stop asking — cache the
preferred definition per (name, file) and invalidate it on an index write —
not to make the scan 18% faster.

## 5. What would change these decisions

- **Section 2** — done for the dominant short-query payload. A real-workspace
  measurement can still inform whether 1,000 is the right bound; queries of
  three or more characters intentionally remain complete.
- **Section 3** — done; see the section.
- **Section 4** — a profile showing `nearestTo` mattering on a real workspace
  rather than on a bucket built to be worst-case. Then cache the answer rather
  than speed up the scan.

Anything here that gets done should re-measure end to end, with the marshal,
on the benchmark named in section 1 — not on a handler benchmark.

## 6. Unresolved caller inference reread and reparsed the workspace — done

Batch `unresolved` already reads every file while building its definition
index. Caller inference used to read every file a second time when its lazy
name-to-caller index was first needed. The workspace-index pass now records
those call-shaped names from the bytes it already holds, so caller lookup adds
no filesystem pass.

The parsed-handler cache also used the editor's 512-entry reset policy during
batch scans. On a workspace with more than 512 possible callers, filling the
cache cleared every earlier parse; later arguments then reread and reparsed the
same handlers. Batch inference has a finite `InferArgsFiles` set and now retains
those parses for the scan's lifetime, while interactive resolver instances keep
the existing bounded policy.

`TestBatchCallerIndexReusesBytesFromWorkspaceIndexing` pins the eliminated
second read pass. `TestBatchHandlerParseCacheDoesNotThrashAtEditorLimit` crosses
the old 512-entry boundary twice and requires exactly one read per handler.

The caller-name pass itself no longer runs a regular expression that allocates
one submatch slice per call. A single linear scan finds `(` and walks backward
over the same ASCII whitespace and word characters; only distinct normalized
names are cloned, so the index cannot retain a complete source string through
one substring. On `BenchmarkCallerNames` with 10,000 calls and 100 distinct
names, five baseline runs took 27.6–28.9 ms and allocated 1.30 MB in 10,031–
10,032 allocations. Three optimized runs took 0.50–0.52 ms and allocated 7.8 KB
in 111 allocations: about 56x faster and over 99% less allocation.

Parallel workspace indexing can encounter the same caller name in an arbitrary
file order. Caller lookup therefore sorts and compacts its small candidate list
before inference, preserving stable alternative ordering and preventing a file
re-indexed during setup from being counted twice. The returned slice is a copy,
so later index updates cannot race a caller walking it.

## 7. Batch scans repeatedly stat the same source files — done

A strict Wheels corpus scan at `f26d68d` spent 79.46 of 99.36 sampled CPU
seconds in system calls. `wheelsSource` alone accounted for 53.44 cumulative
seconds, repeatedly validating metadata for unchanged framework sources.
The profile allocated 28.51 GB over the scan (total allocations, not peak RAM).

`unresolved.Scan` now wraps its filesystem in a concurrency-safe metadata
cache. Each distinct Stat or ReadDir path reaches the underlying filesystem
once, including negative lookups. Nested strict/speculative passes share the
wrapper; a subsequent top-level scan gets a new one. Directory result slices
are copied so callers cannot corrupt another lookup. ReadFile and Walk retain
their existing behavior. Editor and standalone resolver instances are unchanged.

**Assumption:** the input tree does not change during a batch scan. This is
not an atomic snapshot: bytes are still read on demand. Metadata and errors
remain cached until the operation ends, so edits, creates, deletes or permission
changes during a scan require a new scan. Cache storage scales with distinct
queried paths and directory entries, and is released with the scan; no inference
or file-coverage limits were added.

On macOS arm64 / Go 1.27.2, serial alternating runs used the same command:
`unresolved --json --candidates` with the Wheels checkout and its vendor/wheels
root (1,710 indexed and scanned files). No profiling or tests ran alongside
the timed scans. The order was before, after, main, after, before, main,
before, after; binaries were built from `f26d68d`, this change, and
`origin/main` (`769495b`) respectively.

| Binary | Wall seconds | Median |
|---|---|---|
| Before | 28.073, 28.596, 28.737 | 28.596 |
| Metadata cache | 17.248, 16.709, 16.850 | 16.850 |
| origin/main | 4.066, 3.810 | 3.938 |

This change reduces median scan time by **41.1% (1.70x throughput)** against
the task baseline. The full branch remains **4.3x slower than main** on this
command, with materially different resolution work: main reports 11,855
unresolved calls and the branch reports 2,556. That is a remaining performance
gap, not evidence that this branch is faster than main.

`TestMetadataCacheCoalescesConcurrentLookups` failed with caching disabled:
100 concurrent repetitions made 200 stats and 100 directory reads, versus
2 and 1 with the cache. Additional tests cover per-scan refresh, missing-file
results, directory-slice ownership, and live file reads. `BenchmarkMetadataLookups`
is an isolated, repeatable direct-versus-cached filesystem benchmark.

All seven corpus projects were compared per entry in strict and liberal modes,
including candidate details, assumed calls, speculative receiver connections,
and speculative method connections. There were **zero additions or removals**
in any category. Findings remain **12,348 strict / 289 liberal**; indexed-file
and resolved-call counts are unchanged for every project (8,151 indexed files
across the corpus).

A separate optimized Wheels profile sampled 60.40 CPU seconds, of which 34.93
were system calls, and allocated 25.86 GB total (about 9% less). Remaining large
allocation sources include map cloning (~7.9 GB), `allTokens` (~3.9 GB) and
`producerTokens` (~2.0 GB). Investigate reuse within producer evaluation next,
with content/context invalidation and corpus equivalence tests before caching
any resolution results. These allocation figures are sampled totals, not peak
memory or a claim that the remaining work is unnecessary.

The empty-directory metadata microbenchmark measured 37.95–38.50 microseconds
and 1,672 bytes / 8 allocations for a direct Stat+ReadDir pair, versus
37.92–38.11 nanoseconds and zero allocations after cache warmup. Nonempty
ReadDir results still allocate a defensive slice copy; whole-corpus timings
above are the user-visible evidence, not an extrapolation of this microbenchmark.

Validation: `go build ./...`, `go vet ./...`, `go test -short ./...`,
`go test -short -race ./...`, `make lint`, and `git diff --check` passed.

## 8. Association reads, caller tokens and unused producer history — implemented

The post-metadata-cache Wheels profile still spent 33.81 sampled CPU seconds
in filesystem ReadFile calls; association lookup accounted for 27.10 cumulative
seconds. A missing association method caused the same model source to be read
and searched again on every lookup. Association declarations now live in the
existing source cache. They depend only on source bytes, retain first-declaration
precedence, and return a fresh definition value with the requested spelling.
The cache's existing file stamp/index-generation checks and invalidation apply.

Caller argument inference also tokenized complete caller files repeatedly,
including while checking whether an unknown receiver omitted an argument.
Both paths now share a content-checked token cache through the owning resolver.
It uses the existing bounded span-cache policy (reset at 4,096 files), replaces
old content for a file, and stores no inferred receiver or argument types.
Keeping whole-file tokens preserves lexical context and exact source offsets.
Returned tokens are read-only; current consumers only inspect or slice them.

Producer evaluation built and merged an intermediate-state history after every
statement, although only a try body's catch path consumes that history. Normal
evaluation now retains just the final environment and returns. Try bodies still
collect the same intermediate states, including the initial environment; this
is a work-elimination change, not a weaker control-flow rule. Copies needed to
isolate branches and callers remain in place.

All three structural regressions failed with their corresponding optimization
withdrawn. They verify read-once association lookup (including absent methods),
first-match precedence, returned-definition ownership, refresh after edits,
shared caller tokens with allocation bounds and content replacement, and absence
of unused producer history while catch paths retain merged intermediate values.

## 9. Per-call rescans of whole sources — implemented

Profiles of cfwheels and MuraCMS scans showed the time going to work repeated
per call over whole files: regular expressions, tokenising, reading and
parsing the same sources again. Each is now one pass per file or one answer
per key, cached for the scan (reset with the discovery caches):

| Hotspot | Was | Now |
|---|---|---|
| `onlyFileWritesRequest` | every batch file read, lowercased and matched with a regex compiled per request key | `requestWriters`: one scan of each file, an index of key → writing files (`requestWriteCounts`, held to the old regex by `TestRequestWriteCountsMatchTheRegexItReplaced`) |
| `sharedFieldContract` | the request-write regex and a full `parser.Parse` of the file on every evaluation | counts and startup assignments read once per `wheelsSource` (`sourceDerived`) |
| `wheelsWrapperHosts` | each wrapper caller tokenised once per template asked about (3.2 GB of allocation on cfwheels) | `wheelsWrapperCalls`: once per caller |
| `fw1Actions` | a regex over every controller's source per `rc.` call (Mura's `editsite.cfm`: 160 calls, 3s) | cached per section.item |
| `boundEntity` | the service and its bases read and regex-searched per cborm call | cached per path |
| caller inference | caller files parsed one by one at the end of the scan (wheelstest runners, 6s each) | `prefetchHandlerParses` parses them 4 at a time first |
| producer branches | both branch environments copied by `condition` and again by `execute` | `executeOwned` takes the fresh copies (1.1 GB less allocation on cfwheels) |
| batch reads | file bytes always re-read | `CacheMetadata` keeps them, 2 MB per file, 128 MB in all |

Wall time, alternating runs on this machine (10 cores): cfwheels 11.0s → 8.3s,
MuraCMS 8.2s → 5.0s (v0.5.2: 3.5s each). Output is identical per entry on the
seven-project corpus in strict and liberal modes (resolved counts included),
acmeweb and the nine validation apps (`target/resolution/pr244-perf/`).

That left a gap, read at the time as caller inference for common method
names. Measured rather than inferred, it was not; see section 10.

## 10. Repeated method lookups, and memory — implemented

Section 9 ended on a guess: that the lucli deploy commands' inference of
`run`/`start`/`stop` arguments was the critical path and needed a call-site
index. Instrumented, the call-site checks cost 0.2s on cfwheels and 0.7s on
MuraCMS in all; an index would have saved little. What the counters and a
per-file timing found instead:

| Hotspot | Was | Now |
|---|---|---|
| `lookupFunc` | 405,000 lookups on a cfwheels scan, 97% of them repeats, each walking the extends chain and, in a Wheels controller or model, the mixin plan (TestBox's two runners, 3.9s each, were the critical path) | `funcCache`: one answer per path, method and depth for an index generation, kept only where a source cannot change unseen (`IndexTracksFiles`, or a batch scan, `SnapshotScan`) |
| `computedIncludeHosts` | every file naming a template's directory read and lowercased whole for each template asked about: 111 MB live at acmeweb's peak, and most of its scan time | `computedIncludeLines`: each candidate's computed includes found once; a file with none is never read again |
| `inferArgument` | every file mentioning the name parsed before the first is checked: `run` is in 675 files, and the loop stops at the fifth on an `ssh.run()` nothing types | parsed `prefetchWindow` (8) files at a time as the loop reaches them |
| `receiverTypeGuards` | every file tokenised whole (half of `allTokens`' 4 GB on acmeweb) | a file that never names `isInstanceOf` is not tokenised |
| `localAssignmentAt`, `variablesAssignment`, `nativeReassignedAt` | `strings.Split` of the whole file per lookup (1.6 GB on acmeweb) | `sourceLines`: only the lines read, held to the split by `TestSourceLinesMatchSplittingTheFile` |

| | v0.5.2 | before section 9 | before this | now |
|---|---|---|---|---|
| cfwheels | 3.5s | 11.0s | 7.5s, 400 MB | 3.6s, 360 MB |
| MuraCMS | 3.5s | 8.2s | 4.3s, 310 MB | 3.9s, 285 MB |
| acmeweb | | | 30s, 3.4 GB | 11.6s, 1.4 GB |

Peak resident memory, `/usr/bin/time -l`, alternating runs. acmeweb's live heap
at its peak went from 900 MB to 500 MB; resident is about twice that with the
collector's headroom. Output is identical per entry on the seven-project
corpus in both modes (resolved counts and coverage included), acmeweb and the
nine validation apps (`target/resolution/pr244-perf2/`).

What holds acmeweb's peak now: the batch content cache (140 MB, 128 MB
budget; turning it off saves about 150 MB resident and costs 1 to 3s), the
parses in flight in the scan workers, and `wheelsSource` (55 MB of method maps
and producer plans per file, which every producer evaluation reads, Wheels or
not). The largest allocation left is `findClosures` tokenising each file
whole (1.9 GB over an acmeweb scan); it could share one tokenisation per file
with the other span caches, at the cost of holding the tokens.

## 11. Consolidation, copies and per-view work — implemented

| Change | Effect |
|---|---|
| DI/1 policies built once by the owning resolver (`diPolicySet`), not once per application view | FW/1 3.2s, 391 MB → 0.9s, 118 MB |
| `ApplicationConstructor`/`ApplicationMethod`: callers build only what they use, not a whole-file copy per function | 94% of FW/1's peak heap |
| `vfs.ReadString`: readers share the batch cache's text rather than copying bytes out and converting them | one or two copies of each file per read |
| `sourceText`, `localAssignmentAt` walking in place: no line slices copied for the lookups above a call | 2.8 GB on acmeweb |
| `wheelsMethods` keeps a flag, not every token since the last brace (a tag file's whole token stream) | 2.5 GB on acmeweb |
| `statementShape` streams the bracket check `nativeReassignedAt` built a token slice for | 1 GB on acmeweb |
| `fileTokens`: one tokenisation per file shared by caller inference and the loop, closure and guard spans, bounded by `maxHeldTokens` | 4.5 GB → 1.6 GB of `allTokens` |
| `parseCallers`: caller files handed over as their parses finish (in file order when limits are set) | no wait on one slow parse |
| `funcScopedRefFor` reads scopes in place; `compiledPattern` caches name-built regexps; `request_fields` searches without lowering files | |
| `pathCaches`: every cache `InvalidatePaths` clears is one struct, reset at once; `TestCallerViewsCarryEverySetting` holds the view's field list | a cache or setting cannot be left out |

| | v0.5.2 | before section 10 | now |
|---|---|---|---|
| cfwheels | 3.8s, 224 MB | 7.4s, 405 MB | 2.7s, 327 MB |
| Masa | 3.1s, 233 MB | 4.2s, 325 MB | 3.2s, 238 MB |
| ContentBox | 0.9s, 137 MB | 0.8s, 159 MB | 0.6s, 132 MB |
| ColdBox | 0.7s, 151 MB | 0.7s, 136 MB | 0.6s, 118 MB |
| Lucee | 10.2s, 203 MB | 1.4s, 204 MB | 1.1s, 186 MB |
| TestBox | 0.7s, 74 MB | 0.2s, 89 MB | 0.2s, 86 MB |
| FW/1 | 0.7s, 101 MB | 3.2s, 391 MB | 0.9s, 120 MB |
| acmeweb | 33.7s, 1.6 GB | 28.3s, 3.2 GB | 10.1s, 973 MB |

Peak resident, median of alternating runs. acmeweb allocates 14 GB over a scan, from 26 GB. Output is identical per entry on the seven-project corpus in both modes, acmeweb and the nine apps (`target/resolution/pr244-perf5/`).

`TestFoldingAnIdentifierDoesNotAllocate` (not run under `-short`) had been failing since bcac43a: `collectionKeys` lowered each name before joining it into a key. `concatLower` builds the key lowercased in one allocation.

## 12. Parsing twice, listings and held memory — measured

Parsing each file once is not possible as it stands. The scan's parse types
variables from other files' return types (FuncLookup), so it needs the whole
index first; holding every index-time parse until the scan reaches its file
is gigabytes; and the shallow parse drops refs and arguments the index keeps.

| Tried | Result |
|---|---|
| `Declares` skips the second whole-file parse (AllVars) for a name only ever called (`mayDeclareVariable`), bounded to `maxDeclareScans` names per file | kept: 0.75 GB less on acmeweb. Unbounded it cost 3.6s, since the resolver asks many names per file; `TestDeclaresSearchesTheFileABoundedNumberOfTimes` |
| Every directory listing kept in a batch scan (`NewSnapshotDirCache`), shared across caller views | kept: 0.85 GB less on acmeweb |
| FuncLookup answers cached across parses | reverted: the questions are almost all unique (a call hop carries its arguments' text) |
| Member-binding keys built once per write | reverted: no measurable gain |
| Index parses skip member bindings | reverted: changes Slatwall, where a getter returning a member is typed by them in the index |

acmeweb now allocates 12.6 GB over a scan (14.1 GB before this section) and
runs in 9.6 to 11.3s. Held memory is not caches: cfwheels' live heap at its
peak is 130 MB of a 325 MB resident set, the rest the collector's headroom,
so the remaining lever there is allocation, or GOGC/GOMEMLIMIT for batch
runs, which trades CPU for memory.

## 13. Regular-expression audit — implemented

Every regular expression in non-test code was classified by the text it
runs over. Of about 100, these ran over a whole file or a function body on
the scan or editor path without a once-per-file cache, several compiled on
every call. Each now asks `mentions` (`parser.IndexFold`) for a literal the
expression needs before running it, so a text that cannot match is not
scanned; per-call compiles go through `compiledPattern`:

| Where | Literal |
|---|---|
| `lastMemberAssignmentAt` (every untyped `prc.`/`rc.` receiver) | `container.name` |
| `hasWrittenFunc`, `initStoredArg` (per line too), `quotedNameLines`, `setsName` | the name |
| `throughAssigns`, `fw1Assigns` (per line) | `prc.name`, `rc.name` |
| `leafLiteral` | `variables.name` |
| `coldboxTestSubject` | the name and `component` |
| `coldboxPrcResponse`, `mementoFunc`, custom error templates | `response`, `this.memento`, `customErrorTemplate` |
| `existsGuard`, `guardedInstanceOf` | the method, `InstanceOf(` |
| `isMarkupTemplate` (every parse of a tag-free .cfm) | `</` or `<!` |
| `lazyGetterReturn` | `isobject(` (it lowercased the whole file) |

Four were replaced outright in section 12's commit (computed includes,
`textDeclaresLocal`, `declaresInterface`, Wheels associations), each held
to its expression by a test and compared over 40,717 files.

Line numbers counted from the top for each match (`tagLoops`,
`renderSites`, `moduleActions`, `quotedNameLines`) use `lineIndex`, and
`moduleActions` finds a handler's actions once rather than above each
render: all were quadratic in the file's length.

What stays: `componentResolvers` and DI/1 patterns are the user's own; the
rest run on a line, an attribute or an expression, or once per file or
workspace behind a cache. Regular expressions are 3% of an acmeweb scan's
CPU. Output is identical per entry on the seven-project corpus, acmeweb
and the nine apps.

## 14. The language server on acmeweb — measured, two fixes

`scripts/lsp-latency.py <binary> <workspace> <file>...` drives the server
over stdio as an editor would: start, wait for indexing, open each file,
then hover, definition, completion and signature help at 25 calls per file,
30 keystrokes with a completion after each, and one edit outside a function.
`CLIF_CPUPROFILE` profiles the run. On the 12-application acmedev workspace
with acmeweb's three largest files (58,000 and 22,000-line components and
its largest page):

| | before | after |
|---|---|---|
| startup to "indexing complete" (3,736 components) | 1.2s, 135 MB peak | same |
| open a large file, to its symbols (median / max) | 497 / 726 ms | 295 / 451 ms |
| keystroke then completion (p90 / max) | 20 / 23 ms | 9 / 11 ms |
| hover, definition, completion, signature help (p90) | 2-7 ms | same |
| edit outside a function, then the next request | 110-139 ms | same |

- **Startup indexing recorded neither extends nor delegates**
  (`applyIndexResult`), so the first lookup to walk a component's chain read
  and fully parsed it from disk, and each such write to the index cleared
  the lookup cache. A shallow parse reads extends as a full one does
  (13,636 components), and a file that never says "delegate" has none.
- **`scriptReturnExpression` scanned from each assignment to the next `;`
  or `}`**, and CFScript does not need the `;`: in a function written
  without them each assignment scanned to the closing brace. `expressionEnds`
  answers every token from one pass (`TestExpressionEndsMatchScriptReturnExpression`).

A cache of method-return lookups across parses would not help the editor:
every edit that moves a line or re-indexes the file is an index write, so a
generation-keyed cache is empty by the next reparse. The outside-function
reparse is now the parse itself (about 1.7µs a line). The server ignores
`exit` and stops when stdin closes; as a daemon shared by several windows,
that is likely deliberate.

### 14.1 Long sessions, idle memory and failed directory lookups

A simulated session of 1,500 acmeweb files opened, edited and closed holds
latency flat (p90 2-4 ms throughout) and plateaus in memory after about 900
files: bounded caches filling, not a leak (34 MB live at the end). `ps` RSS
overstates what a user sees on macOS, where Activity Monitor reports the
physical footprint (`vmmap -summary`): about 130-165 MB.

- **Idle release** (`idle_memory.go`): once no message has arrived for 5s,
  freed memory the runtime still holds is returned, once per idle stretch and
  only past 64 MB held. Footprint after a 600-file session: 166 -> 130 MB.
- **Failed directory listings are kept for `cfpath.MissTTL` (1s)**: a lookup
  that failed in a directory re-listed it every time, 491 listings in one
  open of a 22,000-line component. A component written into such a directory
  is found after at most a second (the server also drops these caches on a
  save or a watched-file event). Opening it: 448 -> 337 ms.

`ComponentPath` already caches failures (an empty answer is stored).


## 15. An edit outside a function — implemented, and what is left

An edit outside a function makes the editor reparse the whole document (the
deferred reparse, `flushReparse` → `ApplyFullReplace`). On acmeweb, an edit
then a hover, each build serving its own daemon socket (see the note below):

| | `student/persist.cfc` (58,000 lines, 2.6 MB) | `finance.cfc` (1.1 MB) |
|---|---:|---:|
| before | 136 ms | 114 ms |
| now | 55 ms | 54 ms |

What did it, in order (PR #247):

- **The document cache parses without call sites.** Only commands read them;
  `explainCall`/`exportDeps` parse afresh with calls, the dependency loader
  once per file, and `FuncCalls` one function on demand. The types the editor
  answers from are identical with and without calls over 23,280 corpus files.
- **Every parse gates the tag walk on output contexts**, which that
  comparison required: ungated, a `#` in a `<script>` body paired with a later
  one and the walk stepped over a whole `<cffunction>`.
- **Later passes read the tag walk's findings** instead of walking the tags
  again: the variables-/this-scope names re-indexing asks for, and the tags
  the collection passes read (`keepRegionFacts`).
- **Each collection source is read once per parse** (`readSourceExpression`),
  write keys are shared between the member and collection passes, and the
  `structNew` and function-name questions are asked once.
- **Document links are read from the text on request** (`DocumentLinks`).
- Small items: the member pass works out line numbers once, the local-name
  key is built on the stack, and `parseCFFunction` stops its next-function
  search at the close tag and shares the close with `enterFunctionScope`.

**Measuring the editor on acmeweb needs a private socket.** acmeweb has a
config file, so a client started there proxies into any daemon already
serving the workspace — the editor's own. Set `TMPDIR` and `XDG_RUNTIME_DIR`
to a scratch directory for the server under test, or both builds measure the
same running daemon (a profile showing `daemon.Proxy` is the tell).

### 15.1 Where an edit's time goes now

About 46 ms of server CPU per edit on `student/persist.cfc`, nearly all of it
the reparse: the tag walk about 15 ms (handling `<cffunction>` 5 ms, its
`<cfargument>`s 3 ms), the member pass about 10 ms (collecting the writes
3 ms, building their keys 3 ms, both shared with the collection pass), the
collection pass about 5 ms, typing assigned calls about 4.5 ms (mostly
cross-file return lookups), and hover, locking and re-indexing the rest.

### 15.2 Options not taken, for a future pass

**Region reparse does not apply to the files that need it.** The large acmeweb
components are each one tag region: `student/persist.cfc`, `finance.cfc` and
`timesheet/persist.cfc` contain no `<cfscript>` block to split them, and
`portal.cfc`'s 11 regions include one of 1.5 MB. Reusing unchanged regions
would skip nothing there.

**A. Reuse unchanged functions' walk results (estimated 12–14 ms of an
edit).** Re-walk only the changed text and splice each unchanged function's
walk output (functions, refs, pending calls, flow notes, member sets,
collection tags, declarations) in at its new offsets and lines, as
`ApplyEdit`'s in-function path already shifts a function's caches. The
difficulty is that a function's walk depends on what came before it — the
component-level refs a call is typed from (`lookupComponentRef`), the output
state, the open flow blocks, `inFunc` seeding across a split — and an edit
outside a function changes exactly the component-level text. Reuse needs a
fingerprint of everything the walk reads on entering a function, and a
corpus comparison (type facts per file, as below) for each piece of state.
The member and collection passes and call typing would still run over the
whole file, so this saves the walk only.

**B. Make the whole-file passes incremental (most of the rest).** The member
pass, the collection pass and pending-call typing each read every write in
the file. Making them incremental means knowing which writes an edit can
affect through aliases, member chains and returns: a redesign of how types
are inferred rather than an optimisation.

**C. Keep the resolver's cross-file caches across an edit (at most 3–5 ms).**
Every index write moves `Index.Generation`, and re-indexing one file takes
five, so the resolver's generation-keyed caches (method lookups,
`ReturnComponentOf`, `sourceInfo`) refill after every edit although only
this file changed. Skipping re-indexing entirely saved 3.5 ms on
`student/persist.cfc` and 5 ms on `finance.cfc`, an upper bound. A safe
version would skip the index writes (and so the generation move) when the
file's entries are equal by value, and would have to:
  - move the generation on `didSave`, which does not re-index: the resolver
    reads source from disk, and `sourceInfo` trusts its stamp only while the
    generation is unchanged — today a save is picked up at the next edit's
    re-index, and without that it would not be at all;
  - separate the per-function refs `ensureFuncRefsIndexed` adds for a hover
    (they go into the same `fileRefs`), so an equality check is not defeated
    by them and does not leave them stale;
  - re-check every reader of `Generation()`.

**D. Stop `parseCFArguments` at the first non-argument tag (about 3 ms).** It
scans each function's whole body for `<cfargument>`. Arguments come first in
practice — but 5 of 153,889 corpus functions put one after another tag (all
in RustCFML's tests of exactly that), so bounding the scan changes results.

**How to check a change on this path.** Unresolved output on acmeweb, the
nine applications and the corpus catches resolution changes, but not every
change to what a parse records. Compare type facts per file — functions with
their return types, file and per-function refs, scopes, variables — between
the old and new parser over the corpus and acmeweb (23,280 files, about 30s).
That is how the call-extraction and gating differences above were found.

## 16. The batch scan on acmeweb after the shared pipeline — measured, three fixes

`clif unresolved` on acmeweb (twelve applications, eleven configs; 11,926
files indexed, 6,698 scanned), same-run medians:

| build | time | peak memory |
|---|---|---|
| before the shared pipeline (#263) | 5.5-6.0s | 0.97 GB |
| #263 | 6.8-7.7s | 1.35-1.42 GB |
| reuse the scan's resolver, one indexing pool | 5.8s | 1.04 GB |
| + `funcCache` lock, DI built up front | 5.55s | 1.03 GB |

Findings are identical throughout. The regression was `6661c7d` (each
file under its governing config), and two parts of it were waste:

- **A second resolver for the scan's own config.** `configSet` built one
  for every config it met, including the one the scan's resolver came
  from, so every file under it was read by a copy with empty caches.
  `configSet.use` seeds the set with the scan's resolver. Single-config
  scans (portal, memberhub, guesthub) went from about 2.5s to 1.5s.
- **One config's files indexed after another's.** Each group's pool
  waited on its slowest file; `resolve.IndexFilesUnder` indexes them all
  in one pool, each under its own resolver.
- **One lock for sixty caches.** `r.mu` guards nearly every resolver cache,
  so a miss writing any of them blocks every reader. `funcCache` (the
  most contended, 0.8s of workers' time) has its own now. The rest of the
  contention, from a `CLIF_TRACE` trace (`go tool trace -pprof=sync`):
  `tokenCache.put` 0.7s (it also discards the whole cache when full),
  the index's write lock 0.45s, `returnCache` 0.26s (moved to its own `returnMu`
  in section 18 / PR #714), `ComponentPath` 0.13s. The remaining three are not
  acted on.
- **DI policies built on first use.** Each of the eleven resolvers built
  its policies inside a `sync.Once` while every worker reaching a file
  under that config waited: 1.7s of workers' time. `PrepareDI` builds them
  side by side before indexing.

Measured and **not** worth doing: keeping each file's text from the index
pass for the scan. Reading all 19,733 files under acmedev (325 MB) takes
about 0.35s across the cores, and `ReadRegular` is as fast as
`os.ReadFile`, so the cache would save under 0.2s for about 200 MB. The
CPU profile's 12% in `open()` is spread across many cores.

Left, in CPU terms: every `.cfc` is parsed twice (index 3.8s, scan 7.0s
of CPU); `applyMemberBindings` is 3.75s (10%); the `FuncLookup` memo
behind `<cfset>` typing misses often (2.5s); and the eleven configs each
walk the same twelve application folders and parse their
`Application.cfc` files for their DI policies (about 1.7s), which a cache
keyed by workspace folders could share.

## 17. Regressions since v0.5 found by bisecting, and what is left (30 October)

Measured against 42fbd1f (30 September) by building each first-parent merge
and benchmarking `Parse_ScriptCFC`; its allocation count is deterministic, so
it bisects without noise. Times are medians of builds run alternately.

**Fixed.**

| change | what it was | effect |
|---|---|---|
| #309 | the collection-returns pass (bcac43a) re-read every script region for escapes, whose answer only vetoes a whole-struct contract | `Parse_ScriptCFC` 571µs → 377µs (89µs on 30 Sep), 2,142 → 1,313 allocations |
| #310 | `muraObjectArg` ran three whole-template regular expressions per untyped name before asking whether any `dspObject_include` could include the template, in every workspace | Preside 13.9s → 1.8s, ContentBox 1.46 → 0.55s, MasaCMS 3.5 → 1.6s; **acmeweb 24s → 5.7s** (10–12s on 30 Sep) |
| #311 | nothing failed when a parse got six times slower | `TestParseStaysWithinItsAllocationBudget` |
| #312 | `LoadAppMappingsWithInitial` walked every ancestor of each application, twice, opening the same marker files | Lucee: mapping discovery 1.7s → 0.28s of CPU, system time 2.1s → 0.8s |

Unresolved output is byte-identical before and after each fix.

**Peak memory: measured, not changed.** acmeweb peaks at 1.15 GB against
0.33 GB on 30 September. The live heap reaches about 575 MB mid-scan (137 MB
then) and is 50 MB at the end, so it is working state, not a leak. A heap
profile at the peak (a temporary hook writing `pprof.WriteHeapProfile` on
each new post-GC maximum) shows no single holder: file text in the metadata
cache 151 MB (its budget is 128 MB), parses in flight 148 MB, the resolver's
per-file caches (`allTokens` 34 MB, producer plans 25 MB, `sourceInfo`
28 MB, caller index 21 MB) and the index (`CompactDefs` 18 MB). Two levers,
both rejected:
- A smaller content cache *raises* peak RSS (32 MB budget: 1.31 GB; none:
  1.27 GB) and costs 0.3–0.6s, because the files are read again into
  garbage.
- GC settings: `GOGC=50` is 0.89 GB for +8% time, `GOGC=25` 0.78 GB for
  +35%; `GOMEMLIMIT=600MiB` gives 0.70 GB and triples the time. A batch
  default could reasonably be `GOGC=50`; nothing measured says it must be.

**Tag parse: +60% since 30 September, spread over features.** `Parse_TagCFC`
84µs → 131µs. The difference is several correctness features at 5–8% each:
output-context tracking (`trackOutput`), the tag-end index (`tagEnds`), the
member-binding check (`hasMemberBinding`), `<cfreturn>` handling, and a wider
`findTagFuncScopesIdx`. No one of them is worth a change on its own.

**Recording collection writes during the main parse: deferred.** It is what
would close most of the remaining 4x on `Parse_ScriptCFC`, where the second
write scan and the passes reading it are about 60% of the parse. On acmeweb
those passes are 9% of the scan (`applyMemberBindings` 7.7%, of which the
write scan is 2.4% and `walkChainRest` cross-file lookups most of the rest).
The scan would have to reproduce `scanExpressionWritesFrom`'s answers from
inside both parsers, including the closure markers and the `<cfset>` cache.

**Measuring on this machine.** On macOS 27 each GC's `startTheWorld` calls
`kevent` through `netpoll`, about 1 ms a time, so an allocation-heavy
benchmark's wall time is mostly GC count. Compare allocation counts, or run
with `GOGC=4000` (then first-touch page faults inflate `memclr` instead);
`GOMAXPROCS=1` makes the CPU profile attribute it.

## 10. Two whole-file facts were recomputed per function; the Lucee leaf walk — implemented

**Done.** A profile of a MasaCMS scan (4.3 s) put a quarter of its CPU in
`elementReturn`, which ran two regular expressions over the whole file for
every function of it whose return type was looked up (line 41 of
`return_element.go`: 4.0 s of 16.2 s), and a sixth in the `parser.Parse` it
then made, with no options, for every one of the same functions. Whether a
source holds an element return is read once per source
(`sourceInfo.holdsElementReturn`), and the plain parse is kept with it
(`sourceInfo.plainParse`; a parse's lazy parts are locked, and a test shares
one across eight goroutines under `-race`). Masa 4.3 s to 2.6 s, Galaxie
1.28 s to 0.78 s, ContentBox -22%, ColdBox -12%; `unresolved` byte-identical on
the seven corpora.

**Done afterwards: Lucee's leaf-subclass walk** (see the CHANGELOG; 3.65 s to 2.37 s; the generation moves only for files a name can reach, `internal/index/shape.go`). The measurement that led to it: After that, 42% of a Lucee
scan's CPU is `leafSubclassesUncached`, and nearly all of it is one base,
`testbox/system/BaseSpec.cfc` (a stub), walked 476 times at 12 ms
(5.7 s of 6.6 s). The cache is keyed on `Index.ShapeGeneration`, and that
moves about 150 times during the scan: files are indexed as the scan reaches
them (`IndexParsed`, 7,700 shape bumps over 4,500 files), and every one that
is new invalidates every answer. Two cheaper ideas were measured and did
nothing, so they were not kept:
- Remembering `descendsFromDeclared` per (file, parent) pair between the walk
  and the leaf pass: 3.7-4.2 s against 3.9-4.2 s.
- Not moving the generation when a file is indexed again with the same
  extends: the bumps that matter are first-time additions, so the generation
  count was still 152.

What would work is an answer that survives the writes that cannot change it,
which means knowing what a leaf set depends on: the extenders map, and
whatever `ComponentPath` reads when it resolves an extends (mappings, the
directory, the file-name fallback `FindFilesByBasename`, and an ORM
`entityname`). A new file that extends nothing and whose basename and entity
name no `extends` mentions cannot change it, so the generation could move
only for files that could; that needs a count of the names `extends` mentions
kept by every writer of `Index.extends`, and a test for each way a file can
come to matter. About a third of a Lucee scan (3.7 s to about 2.5 s) and
nothing on the other six corpora. A wrong invalidation here is a stale leaf
set in the editor's long-lived process, which is why it is written down and
not done.

**Batch `GOGC=75` as the default: measured, not changed.** Peak resident memory
and time of `unresolved`, mean of three interleaved runs per setting:

| corpus | `GOGC=100` | `GOGC=75` |
|---|---|---|
| Lucee | 318 MB, 3.83 s | 286 MB, 4.07 s |
| MasaCMS | 277 MB, 2.67 s | 252 MB, 2.73 s |
| Galaxie | 154 MB, 0.73 s | 149 MB, 0.80 s |
| ContentBox | 144 MB, 0.70 s | 135 MB, 0.80 s |
| ColdBox | 147 MB, 0.80 s | 137 MB, 0.83 s |
| FW/1, TestBox | 73-75 MB, 0.20 s | 71 MB, 0.20 s |

It saves 3-10% of the memory (2-32 MB) for 0-14% more time, which is the trade
`cmd/clif/batch_memory.go` already describes and declines at this size: the
default stays, and a user who wants less memory sets `GOGC` or `GOMEMLIMIT`.

**A heap floor for batch runs: measured, decided against (2026-12).** Small
heaps collect often (about 60 times in a lint of 700 to 900 files). Holding
ballast so that nothing is collected below a floor, medians of three runs on
four cores:

| run | no floor | 64MB | 128MB |
|---|---|---|---|
| `lint` Wheels | 1.60 s, 163MB | 1.65 s, 220MB | 1.42 s, 295MB |
| `lint` MasaCMS | 2.87 s, 255MB | 2.54 s, 334MB | 2.53 s, 380MB |
| `unresolved` ColdBox | 0.98 s, 150MB | 0.93 s, 193MB | 0.86 s, 235MB |
| `unresolved` ContentBox | 1.08 s, 142MB | 1.03 s, 190MB | 0.93 s, 223MB |

The project keeps memory low rather than buy speed with it, so none was added.
Allocating less comes first: sharing one token list among the lint rules
(`tokenCache`) took a fifth off Wheels' lint for about 20MB.

## 18. Semantic tokens, native lint JSON marshaling, and `returnCache` lock — done (PR #714, 2026-12)

Three isolated hot-path fixes measured on Linux amd64 / Go 1.27.5 using 8-round
alternating benchmark binaries built before and after (`e983fc2` vs `e138f6d`):

- **Semantic tokens (`internal/server/semantic_tokens.go`).** Replaced binary
  search per token with a monotonic `lineOf` cursor over the sorted token stream,
  reused the package-local `isASCII` fast path to skip UTF-16 column conversion
  on ASCII lines, added length pre-checks before `strings.EqualFold` on scope
  names, and exited early when a line contains no scope names. Added
  `TestSemanticTokensNonASCIIUTF16Columns`.
- **Native lint (`internal/lint/native.go`, `rc.go`, `report/format.go`).**
  Removed eager per-finding `json.Marshal` in `collectIssue` (findings are now
  marshaled lazily in `report.WriteJSON` when `Raw` is empty; covered by
  `TestWriteJSONMarshalsIssuesWithoutRaw`) and avoided allocating when resolving
  canonical rule codes (`canonicalRuleCode`). Added
  `BenchmarkNativeLintWithFindings` because `BenchmarkNativeLintAll41Rules`
  produces zero findings on its clean fixture.
- **Resolver `returnCache` (`internal/resolve/resolve.go`, `return_component.go`,
  `discovery_cache.go`).** Moved `returnCache` onto its own `returnMu` +
  `returnEpoch` (matching `funcCache`/`funcMu`), removing it from the contended
  `r.mu` lock identified in section 16.

| Benchmark | Before (median) | After (median) | Delta |
|---|---:|---:|---:|
| `BenchmarkSemanticTokens` (1,200-line CFC) | 648 µs/op | 313 µs/op | **−51.6% (2.07× faster)** |
| `BenchmarkNativeLintWithFindings` (time) | 856 µs/op | 699 µs/op | **−18.3%** |
| `BenchmarkNativeLintWithFindings` (bytes) | 412.6 KB/op | 344.8 KB/op | **−16.4%** |
| `BenchmarkNativeLintWithFindings` (allocs) | 2,258 allocs/op | 1,879 allocs/op | **−16.8%** |
