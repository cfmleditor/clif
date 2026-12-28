# Finished plans and reviews

Kept for the measurements and reasons in them. The work is done, so nothing here
is a to-do list, and file names and counts are as they were when written. For how
things work now, read [the guide](../guide/).

| File | What it was | How it ended |
|---|---|---|
| [FOLDING-PLAN.md](FOLDING-PLAN.md) | Fold from the parser instead of tree-sitter | All steps landed; folding is on by default |
| [PARSE-PASSES-PLAN.md](PARSE-PASSES-PLAN.md) | Read each document fewer times | Landed, except the steps it records as not equivalent or not worth it |
| [SCANNER-CONSOLIDATION.md](SCANNER-CONSOLIDATION.md) | Which parser walker is right where they disagree | All nine steps done |
| [LINT-SCANNERS.md](LINT-SCANNERS.md) | Inventory of the lint rules' own scanners | Moved onto the parser's readers (#635, closed) |
| [NATIVE-LINT-PLAN.md](NATIVE-LINT-PLAN.md) | Replace CFLint with native rules | Native is the only engine; see [CFLINT-REMOVAL.md](CFLINT-REMOVAL.md) |
| [CFLINT-REMOVAL.md](CFLINT-REMOVAL.md) | How native compared with CFLint, and what removing CFLint took out | Removed in December 2026 |
| [docs-driver.md](docs-driver.md) | One Go process for the docs pipeline | Landed as `cmd/docpipe` (#387, closed) |
| [PROJECT-REVIEW-2026-11-19.md](PROJECT-REVIEW-2026-11-19.md) | Project review | All five defects fixed, re-checked in the next review |
| [PROJECT-REVIEW-2026-11-24.md](PROJECT-REVIEW-2026-11-24.md) | Project review | All findings fixed |

[resolution/](resolution/README.md) holds the research notes on resolving calls.

To archive another: move it here, add a row, and update what links to it
(`git grep <name>`). `CHANGELOG.md` is history and keeps the old paths.
