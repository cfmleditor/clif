# Removing the CFLint engines

`linting.engine` `cflint` and `hybrid` are deprecated (December 2026): each
still works and warns once (`config.LintEngineDeprecation`). This records how
the native engine compared with CFLint 1.5.17 before removal, and what to do
first. The counts are `clif lint --compare` on each project, every rule on.

| Project | Matched | Same, other line | Only native | Only CFLint | Native | CFLint |
|---|---:|---:|---:|---:|---:|---:|
| FW/1 | 5,156 | 68 | 326 | 891 | 0.1 s | 16 s |
| TestBox | 3,421 | 514 | 781 | 808 | 0.2 s | 16 s |
| ColdBox | 16,138 | 716 | 3,898 | 3,237 | 0.4 s | 93 s |
| ContentBox | 11,933 | 668 | 2,997 | 1,597 | 1.0 s | 77 s |
| MasaCMS | 36,929 | 1,841 | 5,919 | 8,726 | 1.5 s | 137 s |
| Wheels | 12,897 | 1,285 | 9,173 | 3,726 | 0.9 s | 105 s |

The differences were read on FW/1 and TestBox only, plus ColdBox's
`MISSING_VAR`; the other projects have totals alone.

## Where native is right

- `UNUSED_LOCAL_VARIABLE`, `UNUSED_METHOD_ARGUMENT`: in nearly every one read
  the name is used, in a `throw`, a call, `#…#` or a nested function, or the
  method is an interface's and has no body.
- `VAR_TOO_SHORT`, `VAR_INVALID_NAME`, `VAR_TOO_LONG`: about 92% of what only
  CFLint reports are names native reports elsewhere in the same file.

## Fixed since

- `MISSING_VAR` skipped a variable named after a type (`struct = {…}`).
- Script `loop … {` was not read as a tag, so its attributes were reported as
  undeclared variables. The table above predates both fixes.

## Gaps to settle before removal

- **`MISSING_VAR` on a member write** (`instance.x = 1` with no `var`): CFLint
  reports 12 in ColdBox's test harness that native does not. Decide.
- **Style rules that report fewer names**, not looked into further:
  `LOCAL_LITERAL_VALUE_USED_TOO_OFTEN` (381 on FW/1 and TestBox),
  `STRUCT_ARRAY_NOTATION` (124), `ARG_HINT_MISSING_SCRIPT` (107), `GLOBAL_VAR`
  (78, see LINT-DECISIONS.md), `FUNCTION_HINT_MISSING` (54),
  `IMPLICIT_SCOPE` (49) and `MISSING_SEMI` (26).
- **`COMPONENT_TOO_LONG`** (47): native allows a name of 20 characters by
  default, CFLint 15.

## What removal takes out

`internal/cflint`, `internal/lint/hybrid.go`, `--compare`, `CLIF_CFLINT` and
`CLIF_CFLINT_DIR`, `scripts/fetch-cflint.sh`, the `cflint_embed` build tag and
its CI steps. `cflint.CheckConfigs`, which validates `.cflintrc` files, has to
move first. `clif check` calls its lint check `cflint`: add `lint` and keep the
old name. `.cflintrc` files and `@CFLintIgnore` comments stay.
