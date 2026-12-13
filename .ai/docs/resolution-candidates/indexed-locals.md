# Following a chain on a local struct value

Compared with `9dbd038` on the [eight pinned checkouts](flow-gaps-522.md),
`unresolved --confidence --json` reports 470 unresolved calls (was 473)
and 349 inferred calls (was 346). All prior inference records are identical.
Strict findings remain at 819 and untyped hops at 941.

In Masa's settingsManager.cfc, setSites copies cached elements or reads
them from settingsDAO and then publishes the rebuilt struct to the same
cache. The collection analysis traces both paths to settingsDAO.read().
Its result and the subsequent set() calls point to settingsBean. This
accounts for set at line 521, discoverModules at 522 and discoverContentTypes
at 526.

A local struct can escape to other code. The indexed-local policy uses
these writes only for medium-confidence evidence. It requires a prior
element write and one observed source, checks visibility along the chain
and rejects ambiguous return types before path selection.
