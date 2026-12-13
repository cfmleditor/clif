# ContentBox application helpers

ContentBox at `312f182` declares cbSecurity ^3.0.0 in
`modules/contentbox/box.json`. The [pinned cbSecurity manifest](https://github.com/coldbox-modules/cbsecurity/blob/a890b0cb52b48880bd1eb6afecc183a820e8c75e/box.json)
requires cbcsrf ^3.0.0. In [cbcsrf 3.4.0](https://github.com/coldbox-modules/cbcsrf/blob/a59b647e5763879d9b94315b76dbb41ae7fdf4d4/ModuleConfig.cfc),
`this.applicationHelper` registers `helpers/Mixins.cfm`. Generate the five
signatures from that template and use the existing ContentBox helper scope.

Compared with `e33bd93` across the [eight pinned checkouts](flow-gaps-522.md),
`unresolved --confidence --json` reports 477 unresolved calls (was 483)
and 819 strict findings (was 825). All 342 inferences are unchanged.
The six resolved calls are `csrfVerify` in security.cfc at lines 54, 179
and 264, and `csrfToken` in login.cfm, lostPassword.cfm and verifyReset.cfm
at lines 23, 23 and 25 respectively.
