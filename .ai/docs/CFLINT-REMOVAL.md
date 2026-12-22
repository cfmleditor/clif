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

- `STRUCT_ARRAY_NOTATION` was checked only inside functions, `GLOBAL_VAR` not in
  a template's functions, and `FUNCTION_HINT_MISSING` not on a function with no
  body (an interface's, an abstract one).

## Style rules left reporting less than CFLint

Every finding of these rules that only CFLint makes on FW/1, TestBox and ColdBox
was classified:

- `FUNCTION_HINT_MISSING`, `ARG_HINT_MISSING_SCRIPT`: the hint is there, in a
  doc comment CFLint does not read (`@name.hint`, one above a blank line).
- `GLOBAL_VAR`: all on `this`, a component's own scope, not a shared one.
- `IMPLICIT_SCOPE`: mostly functions passed by name; the rest are a framework's
  `rc`, or set by a `property`, `cfparam` or `savecontent`, or elsewhere.
- `STRUCT_ARRAY_NOTATION`: a key already in brackets, whose container CFLint
  reports (`this.mappings["x"] = 1`); `cfparam`; and `s.n += 1`, which needs the
  key to exist and so does not choose its case.
- `LOCAL_LITERAL_VALUE_USED_TOO_OFTEN`: CFLint counts a literal over the whole
  file, native within a function; `GLOBAL_LITERAL_VALUE_USED_TOO_OFTEN` is the
  rule for the file.
- `MISSING_SEMI`: CFLint reported 4 of 8 missing semicolons in a test file.
  Native reports only a bare name on its own line, by design.

## Decided, and left as they are

- **`MISSING_VAR` on a write to a component's own variable** (`instance.x = 1`,
  `plain = 1`). Native reports it when the file declares the name nowhere, and
  not when it is declared as `variables.instance`: the write then goes to a
  variable the component has. CFLint reports both, unless it is a `property`.
  Copying it would add 438 findings on seven projects, 409 of them in Lucee's
  source, where many sampled are attributes of a script `admin` tag.
- **`COMPONENT_TOO_LONG`** (47): native allows a name of 20 characters by
  default, CFLint 15, which reports names like `DisableLayoutTest`. Kept at 20;
  `ComponentNameChecker.maxLength` in a `.cflintrc` sets it.

## What removal takes out

`internal/cflint`, `internal/lint/hybrid.go`, `--compare`, `CLIF_CFLINT` and
`CLIF_CFLINT_DIR`, `scripts/fetch-cflint.sh`, the `cflint_embed` build tag and
its CI steps. `cflint.CheckConfigs`, which validates `.cflintrc` files, has to
move first. `clif check`'s lint check is already `lint`; its old name `cflint`
keeps working. `.cflintrc` files and `@CFLintIgnore` comments stay.
