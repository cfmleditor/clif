# IoC registration and lookup returns

Compared with `4ff43db` on the [eight checkouts](flow-gaps-522.md),
8,821 files. Run `clif unresolved --confidence --json` separately
for each, including vendor/wheels as a second Wheels root.

| Calls accepted by untypedHop | Before | After |
| --- | ---: | ---: |
| ColdBox | 202 | 180 |
| Masa | 482 | 465 |
| Other six projects | 308 | 308 |
| Total | 992 | 953 |

Compare ResolveCallTarget for each chain by caller file, line, start
byte and method. All 22 registerNewInstance calls now land in WireBox's
Mapping.cfc. The source check covers the locked creation branch and the
standard Binder.getMapping contract. It assumes custom binders honor
that API. Changes to the registration body can invalidate the match.

Seventeen getBean calls in Masa's content and contentOrdering specs
now land in contentBean.cfc. Both specs assign a literal ID in beforeAll.
Only deferred TestBox cases can use it. Reassignment, shadowing and
conflicting registrations block this lookup. Code that runs during
suite discovery cannot assume the hook has run.

The three factory methods accounted for 89 untyped chains before and
50 after (47 getBean and three getInstance). Other calls still use
runtime values, arguments or lookup forms outside these checks.
The change affects target coverage. All 486 unresolved and 339
inferred entries stay unchanged, with 825 strict findings.
