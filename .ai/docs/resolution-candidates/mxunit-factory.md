# MXUnit runner return evidence

The native [runner factory](https://github.com/mxunit/mxunit/blob/5abb373366d80c5d250683a4bcc3686a1d0b0704/framework/TestSuiteRunner.cfc#L86-L93)
calls TestCase on either branch. [TestCase](https://github.com/mxunit/mxunit/blob/5abb373366d80c5d250683a4bcc3686a1d0b0704/framework/TestCase.cfc)
can apply decorators, so the runtime type is uncertain. Use the native
stubs as evidence for public methods, leaving strict lookup and TestBox's
compatibility mapping unchanged.

Compared with the [ContentBox helper scan](contentbox-helpers.md) on the
same eight checkouts, unresolved calls fell from 477 to 473. Inferred
calls rose from 342 to 346. Strict findings stayed at 819 and untyped
hops at 941. The four changes in LuceeTestSuiteRunner.cfc are
`okToRunBeforeTests`, `disableBeforeTests`, `okToRunAfterTests` and
`disableAfterTests` on the local factory result.
