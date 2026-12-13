# Missing parents in nested applications

Compare with `c685aa4` using the eight checkouts and command in
[the flow audit](flow-gaps-522.md). The Wheels input includes its vendor
framework as a second scan root.

| Metric | Before | After |
| --- | ---: | ---: |
| Indexed files | 8,821 | 8,821 |
| Strict findings | 831 | 831 |
| Inferred findings | 331 | 341 |
| Unresolved in confidence mode | 500 | 490 |
| Wheels unresolved in confidence mode | 94 | 84 |

In the Wheels starter app, six components name `tests.Test` and four
name `app.tests.Test`. The candidate in their enclosing directory is
`tests/RocketUnit/Test.cfc`, which extends `wheels.Test`. The bundled
Wheels stub already describes that framework class. The application's
own parent path is the missing link.

The ten groups represent 176 unchecked calls. Direct method lookup on
the proposed parent and its ancestors accounts for 152. The remaining
24 bare calls use four helpers in `auth.cfm` and `utils.cfm`. The source
for `wheels.Global` includes `/app/global/functions.cfm`, which includes
both templates in this application.

Inspect `--confidence --json` under `inferredCalls` with policy
`relocated-base`. Each result carries the original reason and unchecked
count. The mapping is unverified, so these are low-confidence proposals.
They do not change runtime mappings, the strict report, or the resolved
call count. A partial match, multiple parents, a broken or cyclic chain,
or a chained call keeps the group unresolved. Template helpers cannot
satisfy explicit calls through super.
