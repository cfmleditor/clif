# Native lint: decisions on where clif follows CFLint and where it does not

clif's native engine reimplements CFLint's rules. On real code it does not
always report what CFLint does, and sometimes that is on purpose. This file
records each deliberate choice, so a later parity sweep does not "fix" one
back, and so a reader can tell a known difference from a bug.

The decisions below came from a false-positive review of a large production
CFML codebase on 2026-11-30: 1,502 native findings, of which about 1,150
were either false positives or rules its CFLint-based CI never reports.

Each entry gives the rule, what was decided, why, and the test that holds it.

## AVOID_USING_CREATEOBJECT: keep clif's wider rule

**Decision:** unchanged. clif keeps flagging every `createObject(...)` call it
finds, in tags (`<cfset>`, `<cfreturn>`, `<cfif>`) and script, in any
expression position, and the one-argument shorthand.

**CFLint:** flags only `createObject("component", ...)` written as a statement
inside `<cfscript>`. On the reviewed codebase that is 486 findings clif
reports and CFLint does not, all of them tag forms.

**Why:** the wider rule is the more useful one. A `createObject` in a
`<cfset>` is the same call as one in `<cfscript>`, and CFLint's narrowness
there comes from how its scanner walks the code, not from a judgement that
those calls are fine. A project that wants CFLint's count can turn the rule
off in `linting.rules`.

## Experimental rules run only when named in linting.rules

**Rules:** `NEVER_USE_QUERY_IN_CFM`, `FILE_SHOULD_START_WITH_LOWERCASE`
(`Rule.Experimental`, `rules_tags.go`).

**Decision:** an Experimental rule runs only when `.clif.json`'s
`linting.rules` turns it on by name (`"on"`, `"true"`, `"enabled"` or a
severity). A `.cflintrc` `includes` entry or `linting.includes` does not.

**CFLint:** these two are in CFLint's "Experimental" rule group. CFLint
1.5.17 reports neither: checked with the rule listed in a `.cflintrc`
`includes`, in a `-configfile`, and with `-rulegroups Experimental`, on a
file named `Page.cfm` holding a `<cfquery>`. A project linted by CFLint in
CI never sees them; clif reported 487.

**Why name-only:** an includes list is usually a copy of the CI's list, so
honouring it would keep reporting what CI never does. Naming the rule in
`linting.rules` is a deliberate act, so it is the switch.

**Test:** `TestExperimentalRulesRunOnlyWhenNamedInLintingRules`.

## IMPLICIT_STRUCT_CREATION: what counts as initializing a variable

**Decision:** three more things initialize a name before a dotted or indexed
assignment to it (`x.y = ...`, `x[k] = ...`), so that assignment is not
reported (`rules_implicit_struct.go`):

1. **A `variables.x = ...` or `this.x = ...` in any method of the
   component**, not only in the pseudo-constructor
   (`collectComponentInitVars`). `init()` setting `variables.cache = {}`
   initializes `cache` for every other method. The order methods run in is
   not checked: a method called before `init()` would be missed, which is
   the price of judging each file on its own, and CFLint does not check it
   either. On the reviewed codebase this was 85 findings.
2. **A method copying its arguments into the variables scope**,
   `variables[key] = arguments[key]` (the same loop variable on both sides)
   or `structAppend(variables, arguments)`. Each of that method's arguments
   counts as initialized component-wide (23 findings). The pattern is matched
   narrowly on purpose: a copy from anything else, or under another key, is
   not trusted.
3. **A dotted `<cfparam>`.** `<cfparam name="cfg.mode" default="x">` creates
   `cfg` when it is missing, so it initializes `cfg` (`recordParamRoot`).
   Output-binding attributes (`<cfquery name="a.b">`) still do not: they
   write into a struct that must already exist.

**Tests:** `TestImplicitStructSeesAnotherMethodsInit`,
`TestImplicitStructSeesArgumentsCopiedIntoVariables`,
`TestImplicitStructSeesADottedCFParam`.
