# Roadmap and Open Work

Top-level index of what remains across `clif`, linking open GitHub feature
issues, scheduled deprecations, and the per-subsystem backlogs in `.ai/docs/`.
Each subsystem doc remains the source of truth for its measurements and design
notes.

Last updated: 2026-12-23 (against `main` at `e138f6d`, `VERSION` `0.9.7`).

## Release readiness

- `main` is ~50 commits ahead of `v0.9.7` with all user-facing changes recorded
  under `## [Unreleased]` in [`CHANGELOG.md`](../../CHANGELOG.md):
  - `cflint` and `hybrid` lint engine deprecation warning
  - Native lint parity fixes and `UNRESOLVED` CLI/editor parity
  - Resolver inference improvements (`isInstanceOf` negative guards, array
    literal / `filter` / `map` / `reduce`, inline cborm queries, cbvalidation
    targets)
  - Security hardening (PR #712; all F-01–F-08 findings resolved)
  - Hot-path performance wins (PR #714: semantic tokens, native lint,
    `returnCache` lock split)
- Release procedure (`CLAUDE.md` § Release): run `make release-dry <version>`
  first, then `make release <version>` (runs build, full tests, lint, and
  `make vuln` before committing and tagging).

## Planned features (open GitHub issues)

| Issue | Feature | Summary |
|---|---|---|
| [#630](https://github.com/cfmleditor/clif/issues/630) | **TestBox spec discovery, code lenses, and test tree** | Discover specs extending `testbox.system.BaseSpec` / `coldbox.system.testing.BaseTestCase`, BDD blocks (`describe`/`feature`/`story`/`given`/`when`/`it`/`then`), and xUnit `test*` methods. Expose Run/Debug code lenses (`clif.runTests`) and `clif.listTests` for editor Testing views, resolving runner config from `.clif.json` (`tests.runnerUrl`) or `box.json` (`testbox.runner`). |
| [#629](https://github.com/cfmleditor/clif/issues/629) | **Model columns: hover, completion, and dynamic finders** | Model column metadata for Wheels, Quick, and ORM entities. Schema sources in priority order: static replay of `cfmigrations` / Wheels migrator files, live introspection snapshot (#628) or configured datasource, and checked-in schema dumps (`schema.sql`/JSON). Powers model hover, `model.` property completion, Wheels dynamic finders (`findOneBy<Col>`, `findAllBy<Col>And<Col>`), and `where="..."` columns. |
| [#628](https://github.com/cfmleditor/clif/issues/628) | **Opt-in live introspection of a running app** | Strictly opt-in, read-only query of a running CFML server for WireBox mappings (`getBinder().getMappings()`), registered routes (`getRoutes()`), settings (`getSettingStructure()`), ORM/Quick/Wheels model metadata (feeds #629), and engine mappings/custom tag paths (`getApplicationSettings()`). Needs a transport decision (JDWP/DAP eval vs. small installed CFML endpoint/module), a disk-cached offline snapshot, and `clif explain` attribution ("live snapshot"). |

Suggested sequencing: **#630** is self-contained and builds directly on the
framework document-symbol work from #631; **#629** can ship static migration
replay independently while designing the schema snapshot interface that **#628**
later populates.

## Maintenance and deprecations

1. **Remove legacy `cflint` and `hybrid` lint engines** —
   [`CFLINT-REMOVAL.md`](CFLINT-REMOVAL.md)
   - Both engines are deprecated and emit a one-time warning
     (`config.LintEngineDeprecation`).
   - **Prerequisite:** ship at least one release carrying the deprecation
     warning before removal.
   - `CheckConfigs` (`.cflintrc` validation) already moved into `internal/lint`
     (PR #713), leaving only `internal/lint/factory.go` and `--compare` in
     `cmd/clif/cflint.go` importing `internal/cflint`.
   - Removal deletes `internal/cflint`, `internal/lint/hybrid.go`, `--compare`,
     `CLIF_CFLINT`/`CLIF_CFLINT_DIR`, `scripts/fetch-cflint.sh`, and the
     `cflint_embed` build tag / CI steps. `.cflintrc` and `@CFLintIgnore` stay.
2. **Go linter upkeep (Stage 6)** — [`LINT-PLAN.md`](LINT-PLAN.md)
   - Stages 1–5 and follow-ups are complete. Review newly added rules whenever
     `GOLANGCI` is bumped in `Makefile`.
3. **Framework stubs and module helpers** —
   [`RESOLUTION-OUTSTANDING.md`](RESOLUTION-OUTSTANDING.md)
   - Generate `moduleHelpers` (`internal/resolve/modules.go`) instead of
     maintaining it by hand, and consider versioned framework stubs when a
     project targets an older or newer framework API.

## Subsystem backlogs and audits

| Document | Area | Current status |
|---|---|---|
| [`RESOLUTION-OUTSTANDING.md`](RESOLUTION-OUTSTANDING.md) | Call resolution | Single open list across the 7-project corpus (680 total findings). Zero known wrong answers; small remaining groups in ContentBox (10), TestBox (8), and ColdBox (1), plus stub upkeep. |
| [`GALAXIE-REMAINING.md`](GALAXIE-REMAINING.md) | Call resolution (Galaxie Blog) | 264 findings on Galaxie Blog (`d40017b`, no `.clif.json`), uninvestigated beyond initial grouping. |
| [`RESOLUTION-GAPS.md`](RESOLUTION-GAPS.md) | Call resolution methodology | Corpus setup, measurement rules, and history of resolved gaps. Read before changing `internal/resolve`. |
| [`PERFORMANCE-GAPS.md`](PERFORMANCE-GAPS.md) | LSP & batch performance | Measured hot-path and batch scan costs, closed decisions, and verified gains through PR #714 (semantic tokens, native lint JSON, `returnCache` lock). Remaining lock contention in `tokenCache.put` and batch index writes; deferred collection-write unification. |
| [`PERFORMANCE-CORPUS-FOLLOWUPS.md`](PERFORMANCE-CORPUS-FOLLOWUPS.md) | Parse & fold performance | Real-corpus verification notes and ideas left for future corpus-backed profiling. |
| [`PARSER-GAPS.md`](PARSER-GAPS.md) | `internal/parser` vs. grammar | Discrepancies surfaced by `make gapcheck` (`internal/tsoracle`). |
| [`GRAMMAR-GAPS.md`](GRAMMAR-GAPS.md) | `tree-sitter-cfml` grammar | Constructs the grammar refuses compared against RustCFML (upstream grammar work). |
| [`FORMATTER-ISSUES.md`](FORMATTER-ISSUES.md) | Formatter | Whitespace-only guard audit; Section 4 tracks remaining edge cases. |
| [`SECURITY-AUDIT.md`](SECURITY-AUDIT.md) | Security | 2026-12-22 audit across LSP confinement, daemon IPC, DAP listen, CFLint runner, pprof, MCP, SQLite, HTML, and installers. All findings (F-01–F-08) fixed; `govulncheck` clean. |
| [`WORKSPACE-SUPPORT-PLAN.md`](WORKSPACE-SUPPORT-PLAN.md) | Multi-app workspaces | Ergonomics notes from multi-application workspace clean-ups. |
