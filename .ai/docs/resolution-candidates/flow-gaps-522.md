# Where the remaining calls lose their targets

Baseline `ca7bd21`. Run `clif unresolved --confidence --json` separately
on each checkout. Include `vendor/wheels` as a second input to Wheels.
The eight scans index 8,821 files in total.

| Checkout | Revision | Unresolved before | After |
| --- | --- | ---: | ---: |
| FW/1 | d7fb9ad | 14 | 10 |
| ColdBox | c318d8d | 86 | 83 |
| Wheels | ef04365 | 100 | 100 |
| TestBox | af36cdd | 15 | 15 |
| Lucee | 4602447 | 159 | 152 |
| ContentBox | 312f182 | 46 | 46 |
| Masa | 6963831 | 77 | 77 |
| Galaxie | d40017b | 25 | 25 |
| Total | | 522 | 508 |

Strict findings fell from 841 to 831. Three Lucee array chains recovered
the literal receiver, four calls reached named subcomponents, and three
ColdBox calls reached callbacks installed just before a factory returned.
Four FW/1 calls moved into the inferred set (319 to 323). Literal factory
roots disambiguate the component, but runtime registrations could override it.
The resolved-call count includes newly captured calls, so use the finding
delta to assess progress.

## First missing evidence

Group by the relationship in each finding's method evidence. These are
diagnostic categories, not estimates of how many calls should resolve.

| Missing evidence | Before | After |
| --- | ---: | ---: |
| Receiver type | 174 | 174 |
| Bare function binding | 91 | 91 |
| Method on selected component | 81 | 74 |
| Source or context | 81 | 74 |
| Inheritance binding | 60 | 60 |
| Native method | 19 | 19 |
| Grouped base failures | 16 | 16 |

For the baseline, tracing matched 505 individual sites to their resolution
steps and prior assignments. The 16 grouped bases represent 248 unchecked
calls. One TestBox site in EventHandler.cfc used carriage returns. Reading
the same decoded text in both passes restores the site match.

## Next investigations

1. Trace receiver writes within each closure. Of 173 traced receiver
   failures, 49 involve chains and 33 were flagged for possible rebinding
   (five overlap). Separate independent locals from true reassignment.
   Check the CLI stack in PackagesMainCliSpec and the duplicated map in
   LDEV3805. A method name alone would be weak evidence across all 174
   receivers, with 90 ambiguous declarations, 58 absent and 26 unique.
2. Check the 45 missing component paths and 16 grouped bases against the
   actual application mappings and installed dependencies. Ten grouped
   findings involve RocketUnit. Keep missing dependencies visible. For the
   other 29 context failures, trace the first unknown return in each chain.
3. Inspect the execution context of LDEV6377_regression.cfm before adding
   any globals. It accounts for 39 bare calls (33 writeln, five typeof and
   one isString). Similar spelling to JavaScript provides no binding.
4. Check mismatches against source contracts. For example, compare Blog
   and BlogOption setters in Galaxie's importBlogCfc.cfm. Preserve tests
   of deliberately unwired services and missing methods. A test directory
   alone is insufficient evidence to exclude any of the 230 baseline
   findings under test or tests.
