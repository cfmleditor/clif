# Resolving calls: what is outstanding

The one list of open work for the resolver. It replaces about forty research notes,
now in [archive/resolution](archive/resolution/README.md), written when the corpus
gave over 12,000 findings. Their open items were checked against the report below
on 2026-12-22. For causes already fixed and how to measure, see
[RESOLUTION-GAPS.md](RESOLUTION-GAPS.md).

## Where the report stands

`clif unresolved --json` at `ff523cf1`, each project with its framework presets
(Masa with `scripts/corpus/masacms.json`). Name `vendor/wheels` as well as the Wheels
checkout: a scan skips `vendor` otherwise, which leaves most of Wheels unmeasured.

| Project | Commit | Findings |
|---|---|---:|
| Lucee | `4602447` | 199 |
| Wheels, with `vendor/wheels` | `ef04365` | 149 |
| MasaCMS | `6963831` | 92 |
| ContentBox | `312f182` | 82 |
| ColdBox | `c318d8d` | 76 |
| TestBox | `af36cdd` | 65 |
| FW/1 | `d7fb9ad` | 24 |
| **Total** | | **687** |

ContentBox has since gone from 82 to 75, for a total of 680.

| What is reported | Findings | In tests or examples |
|---|---:|---:|
| A receiver whose component is unknown | 288 | 117 |
| A function declared nowhere the call can reach | 214 | 115 |
| A component that does not exist | 51 | 30 |
| A method missing on a known type | 94 | 46 |
| A chain past a call that is not found | 24 | 6 |
| A base component that does not resolve | 16 | 14 |

Many are true: the function, method or component is not in the project. Only the
first row is mostly missing inference, but its largest group, 12 findings on `details` in
the Wheels CLI's `generate/route.cfc`, is a bug there: `details` is a local of `run()`, and
two other functions use it. The report now says so (`internal/resolve/local_elsewhere.go`).

## Outstanding: wrong answers

None known. The two found on 2026-12-22 are fixed: an expression-bodied arrow's
parameter now hides an outer variable of the same name, and of several assignments
on one line a call reads the last before it (`internal/resolve/same_line_test.go`).

One limit is deliberate: more than 4 KB into a line, as in minified code, positions
are not recorded (`maxColumnSearch`) and the first assignment on the line is read.

## Outstanding: types that could be inferred

All reproduced in a small file; none is a large group in the corpus.

| Gap | Example |
|---|---|
| What `map()` returns | `[ 1 ].map( function( n ){ return new Other(); } )[ 1 ].x()` |
| What `reduce()` returns | the initial value's component |
| Elements after `filter()` | `list.filter( f ).each( function( y ){ y.x(); } )` |
| A negative guard | `if ( !isInstanceOf( v, "Other" ) ) return; v.x();` |

Small groups in the corpus, each needing its own look:

- **ContentBox, 10:** `arguments.content`, `item`, `arguments.menuItem` and `args.menuItem`:
  content and menu items passed through untyped arguments whose callers are untyped too, or
  hand over more than one kind.
- **TestBox, 8:** `controller` in the old ColdBox copy its tests carry.
- **ColdBox, 1:** `ehBean` in `HandlerService`, once the largest open ColdBox item.
- **Galaxie Blog:** not measured here; see [GALAXIE-REMAINING.md](GALAXIE-REMAINING.md).

## Outstanding: upkeep

- `moduleHelpers` (`internal/resolve/modules.go`) is written by hand; the stub generator
  could produce it, and could cover more ColdBox modules.
- Stubs are one version per framework, so a project on another version sees the wrong API.

Both are described in [RESOLUTION-GAPS.md](RESOLUTION-GAPS.md).

## Settled: do not reopen without new evidence

- **An argument, request key or custom tag attribute is typed only when every caller or
  writer agrees.** Relaxing that types more and reports wrong methods.
- **FW/1 `rc.user` and ColdBox integration specs' `e`** stay unknown: the writers
  disagree, and `execute()` adds members to the event at run time.
- **A declared `struct` return does not type a variable**: a component satisfies it.
- **Mura's `beanIterator` element stays unknown**: its entity is state set at run time.
- **Guessing stays opt-in** (`--speculative*`, `--assume-open-world`); see
  [RESOLUTION-SPECULATIVE-CONNECTIONS.md](RESOLUTION-SPECULATIVE-CONNECTIONS.md).

## Done

Groups the notes called open that have few or no findings left:

| Group | Then | Now |
|---|---:|---:|
| Wheels application factory and controllers | 4,552 | 0 |
| Mura scope, `$` | 3,916 | 1 |
| ContentBox migration callbacks | 884 | 0 |
| Wheels copied model methods | 404 | 0 |
| Mura display and feed arguments, `entity`, `attributes.bean` | about 510 | 1 |
| InternalRequest `filecontent` | 250 | 0 |
| Lucee driver Field and Group | 178 | 0 |
| Wheels engine adapter | 148 | 4 (`this.adapter` in the migrator) |
| TestBox reporter `variables.helper` | 108 | 0 |

"Now" counts findings that name the group's receiver. It does not claim every rule a
note proposed was built: some calls resolve another way, and some are accepted as dynamic.
