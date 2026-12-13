# Conflicting constructor and property types

Compared with `19f3767` on the [eight pinned checkouts](flow-gaps-522.md)
using `clif unresolved --confidence --json`. The 8,821 indexed files
produced 825 strict findings in both runs. Inferred calls rose from 339
to 342 and unresolved calls fell from 486 to 483. Untyped hops stayed at 941.

The three changes are in ColdBox's `JDBCMetadataIndexer.cfc` at lines
97, 153 and 179. The store property names the indexer itself. Its only
write copies the required constructor argument, and `JDBCStore` passes
itself there. It declares `getNormalizedId()`. The same evidence leaves
`size()` unresolved because `getSize()` has a different name.

The `constructor-argument` policy retains the original diagnostic with
low confidence and unproven ownership. It requires one observed component
with a visible method. Conflicting targets, unknown or omitted arguments,
and possible runtime construction prevent this inference. The normal
resolver continues to use the declared property type.
