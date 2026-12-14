# Model evidence when WireBox registration is missing

Compared with `d5a07c4` across the [eight pinned checkouts](flow-gaps-522.md),
`unresolved --confidence --json` reports 465 unresolved calls (was 470)
and 354 inferred calls (was 349). All 819 strict findings remain.

The Wheels CLI browser install command injects `BrowserService@wheels-cli`.
Its own ModuleConfig declares that namespace and disables automatic model
mapping. The unique BrowserService.cfc under its models directory declares
all four methods called in run (five calls including two to sha256).
The source suggests which implementation the author intended. The
application may still fail to inject it.

The low-confidence wirebox-model policy preserves the original missing
component reason and possible declarations, including both getManifest
locations. It requires an explicit property injection, a unique namespace
and model, and multiple matching methods. Unknown mapping policy, an
explicit ID mapping, nested module boundaries, property reassignment or
inaccessible methods prevent this suggestion.
