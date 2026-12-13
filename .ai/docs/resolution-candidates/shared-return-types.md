# Return types from shared framework variables

Compare with `802c320` using the [eight checkout scans](flow-gaps-522.md).
The same 8,821 files were indexed. All 486 unresolved entries in
confidence mode were unchanged. Strict findings fell from 827 to 825.
Two previously inferred Masa calls to `messageFormat` in
`dsp_tag_cloud.cfm` left the report. The inferred count fell to 339.

| Calls accepted by the untypedHop rule | Before | After |
| --- | ---: | ---: |
| Wheels | 153 | 99 |
| Masa | 518 | 482 |
| Other six projects | 411 | 411 |
| Total | 1,082 | 992 |

For the two changed projects, compare ResolveCallTarget before and after
by caller file, line, start byte and method name. Of the calls that used
to stop on an unknown return, 54 now have targets in Wheels'
engineAdapters/Base.cfc and 36 in Masa's settings/settingsBean.cfc.
Two more Masa calls make it past getSite() but still stop on
getRBFactory(). They remain in the 992.

The Wheels adapter getter reads either application.wheels.engineAdapter
or application.$wheels.engineAdapter. Both preset names point to the same
API. In Masa the preset identifies application.settingsManager, so the
return of its getSite() method can be followed. These are static targets
under the configured framework rules. The runtime implementation can vary.

Only anchored variable matchers with fixed, available targets participate.
Conflicting files, no-follow rules and unknown return branches cannot
supply a unique result. The existing flow evaluator handles assignments
and branch joins. This change leaves the untypedHop acceptance rule intact.
