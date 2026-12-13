# Source trials for repeated unresolved calls

The summary from `make resolution-report` ranks patterns across scans by the missing relationship and the number of matching source declarations. Within each row, look for a repeated receiver or method in one file. Check its scope and actual owner before attempting a fix.

These three experiments change copies of the input projects. They leave CLIF's rules, shipped stubs, source pins and official baseline alone. The first two groups have one matching declaration each. The third has none for the three names in question.

| Project and revision | Before | After | Removed | Added |
|---|---:|---:|---:|---:|
| TestBox af36cddb7b6882deab7bebb5af7f4b4d89ef66a4 | 76 | 35 | 41 | 0 |
| Wheels ef0436596635d3a717ff81bddb7af048af442f7b | 204 | 192 | 12 | 0 |
| Lucee 4602447e6cd76acd0ce5cb7aca6f4369ad11fe20 | 249 | 210 | 39 | 0 |

- TestBox already uses `variables.assert.getStringName()` in two messages. Use that same assertion object in the other messages.
- Wheels declares `details` locally in `run()`. Retrieve the same service only on the error paths in the two private helpers. This avoids extra lookups for valid routes.
- Lucee's LDEV-6377 page uses `writeln` 33 times, `typeof` five times and `isString` once. Try page output with a newline, a null-aware Java class name and a Java string check. These are proposed semantics. Check the output destination and null behavior in the intended runner.

The eight-scan total would move from 920 to 828 with the other five scans held constant. These figures use the combined tree of CLIF PRs #575–589 (0b8731b927a84c05824eda7587e4e118370c99c2). They measure static resolution only. Exercise failing assertions, invalid routes and the regression page in their CFML runtimes before proposing upstream changes.

## Reproduce

Use disposable checkouts at the revisions above. Configure the frameworks in each checkout's .clif.json as `["testbox","commandbox"]`, `["wheels","testbox","commandbox"]` and `[]` respectively under the `frameworks` key. From the CLIF root with absolute checkout paths in TESTBOX, WHEELS and LUCEE, run the same scanner before and after applying the generated patches.

```bash
set -eu
trial=.ai/docs/resolution-candidates/source-trials/trial.py
mkdir -p target/source-trials
go build -o target/source-trials/clif ./cmd/clif
run_trial() {
    name=$1
    root=$2
    output="$PWD/target/source-trials/$name"
    python3 "$trial" "$name" "$root" > "$output.patch"
    git -C "$root" apply --check "$output.patch"
    target/source-trials/clif unresolved --json "$root" "${@:3}" > "$output.before.json"
    git -C "$root" apply "$output.patch"
    target/source-trials/clif unresolved --json "$root" "${@:3}" > "$output.after.json"
}
run_trial testbox "$TESTBOX"
run_trial wheels "$WHEELS" "$WHEELS/vendor/wheels"
run_trial lucee "$LUCEE"
```

The generator checks the source bytes and prints a patch to standard output. The Bash example applies it. Compare complete JSON rows as multisets to preserve repeated calls on the same line.
