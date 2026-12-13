# Wildcard imports in CFScript

Compare with `4a60fbf` using the [eight project scans](flow-gaps-522.md).
Across 8,821 files the strict report falls from 831 to 827 findings and
the confidence report from 490 to 486 unresolved. The inferred count
stays at 341. All four changes are in ColdBox's LogBoxBuildTests.cfc.

The spec imports `coldbox.system.logging.*` and constructs `new LogBox()`.
The checkout contains five LogBox.cfc files. A basename search picked
a configuration class missing getConfig(). The imported logging class
has accessors and a config property, so its generated getter is valid.

The four downstream calls are two pairs of getCategories() and keyArray().
Run `clif explain --root <coldbox> <spec> 35` to inspect the receiver.
The getter has no declared return component. The existing untypedHop
rule accepts the remainder, increasing that rule's ColdBox count from
198 to 202. These four calls still lack end-to-end verification. The
next missing evidence is the validated config stored by configure(),
which accepts objects as well as struct and path inputs.

An explicit import takes precedence. Multiple wildcard packages naming
different files produce an unresolved finding with every matching class,
even if only one declares the called method. The report retains the
qualified names and lists the matching files when candidates are enabled.
