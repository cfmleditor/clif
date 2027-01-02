# Native lint: decisions on where clif follows CFLint and where it does not

clif's native engine reimplements CFLint's rules. On real code it does not
always report what CFLint does, and sometimes that is on purpose. This file
records each deliberate choice, so a later parity sweep does not "fix" one
back, and so a reader can tell a known difference from a bug.

**Matching CFLint is not a goal (2026-12-28).** A rule reports what is right for
CFML. "CFLint does not report it" is no reason to leave a finding out, nor "CFLint
does" to keep one; entries below that argue that way are history and may be
revisited. What stays is what projects already have written down: rule codes,
`.cflintrc` files and `@CFLintIgnore` comments.

The decisions below came from a false-positive review of a large production
CFML codebase on 2026-11-30: 1,502 native findings, of which about 1,150
were either false positives or rules its CFLint-based CI never reports.

Each entry gives the rule, what was decided, why, and the test that holds it.

After the changes below, the same codebase reports 840 findings (from 1,502):

| Rule | Before | After |
|---|---|---|
| NEVER_USE_QUERY_IN_CFM | 467 | 0 |
| FILE_SHOULD_START_WITH_LOWERCASE | 20 | 0 |
| IMPLICIT_STRUCT_CREATION | 264 | 155 |
| IMPLICIT_SCOPE | 162 | 101 |
| UNUSED_PRIVATE_METHOD | 58 | 51 |
| SQL_SELECT_STAR | 3 | 3 |
| GLOBAL_VAR | 3 | 5 |

AVOID_USING_CREATEOBJECT (486) is unchanged, by decision. GLOBAL_VAR gains
three real references CFLint's scanner misses and loses one finding that an
`@CFLintIgnore` now covers (see its entry).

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

## IMPLICIT_SCOPE: four readings fixed, three left as they are

**Fixed** (`rules_scope.go`):

1. **A template function reads a page variable set later.** In a `.cfm`, a
   read inside a function counts as established by a page write anywhere in
   the template, not only above it: the function runs when it is called,
   not where it is written (10 findings). Reads outside functions still need
   the write first.
2. **`<cfparam name="VARIABLES.x">`** sets `x` for an unscoped read
   (`#x#`); the variables scope prefix used to be dropped as a scope, so
   nothing was recorded (5).
3. **`DOES NOT CONTAIN`** is an operator: `does` and `contain` join the
   operator words beside `contains` (2). The cost is that a variable really
   named `does` or `contain` is never reported.
4. **`case x: { ... }`** opens a block, not a struct literal, so the
   assignments in it are writes (1). A `case` or `default` key inside a
   struct literal (`{default: {c = 1}}`) is still a struct
   (`isCaseLabelColon`).

**Left as they are:**

- **Loop-carried reads** (60): a read inside a loop before the line that
  first sets the variable, e.g. `PageNo` set at the bottom of a paging loop.
  CFLint reports these too, and the first pass really does read an unset
  variable unless something before the loop sets it.

## IMPLICIT_SCOPE: what is read, and what is set, in a component

**Decision:** a tag function's `<cfif>`, `<cfreturn>`, tag attributes and
`<cfoutput>` text are read, as a page's are; only its `<cfset>` and script were.
In a query loop whose columns are known, only they are exempt, not every name.
A name counts as set where the component's body, a component it extends or a
template it includes sets it, or where a string in a tag's `attributeCollection`
names it. The words of `GREATER THAN`, `LESS THAN OR EQUAL TO` and `EQUAL` are
operators where they stand as one.

**Left as they are:** `dao.save()`, where nothing sets `dao`, is not reported:
frameworks inject objects no file sets. A name only another function sets, with
no scope, is.

**Tests:** `TestImplicitScopeReadsATagFunctionsTags`,
`TestImplicitScopeKnowsWhatAComponentIsGiven`.

## IMPLICIT_SCOPE: names set by other templates in the same scope

**Decision:** in a `.cfm`, a name is established by any template that runs
in the same variables scope (`rules_scope_workspace.go`):

1. **A custom tag setting `caller.x`** (`caller.x = ...`, `caller["x"] =
   ...`, or a tag binding `caller.x`), from the tag call on. The tag's
   template is found as go-to-definition finds it: `cf_`, `cfmodule`,
   `cfimport` prefixes and configured tag paths.
2. **A template this one includes**, from the include on, two levels of
   includes deep, its own custom tags included.
3. **A template that includes this one**, up to three levels up. Where in
   the includer the name is set is not checked (the includer may set it
   after the include); a name it never sets is still reported.

**CFLint:** judges each file alone, so it reports all three. On the reviewed
codebase they were 43 findings (26 custom tag, 15 includer, 2 include), and
all 43 go.

**Needs the workspace.** The editor's resolver has the include graph from
indexing; `clif lint` and `clif check` now record every CFML file's include
list under the project before linting (`indexIncludes`). With the
templates the rule then reads, a lint of 6,800 files went from about 5.5s to
about 6.7s. The project is the config's `workspacePaths`, or else what was
linted and the folder of the `.clif.json` above it (`cliWorkspaceFolders`), so
a file linted alone gets what a run on the whole project gives it. With no
config above it only its own folder is read.

**Test:** `TestImplicitScopeSeesWorkspaceWrites`.

**Tests:** `TestImplicitScopeLetsATemplateFunctionReadALaterPageVariable`,
`TestImplicitScopeSeesACFParamInTheVariablesScope`,
`TestImplicitScopeReadsDoesNotContainAsAnOperator`,
`TestImplicitScopeSeesACaseBlock`.

## SQL_SELECT_STAR: wider than CFLint, TOP and DISTINCT included

**Decision:** report `SELECT *`, `SELECT DISTINCT *` and `SELECT TOP n *`
(`findSQLSelectStar`). First made the other way (match CFLint, drop the last
two) and reversed the same day: they are select-stars alike, and dropping
them lost a real one on the reviewed codebase (`SELECT top 1 * FROM
paraddress`).

**CFLint:** 1.5.17 reports only `SELECT *` with nothing between (checked on
one file holding all three). clif therefore reports more than a
CFLint-based CI does: 3 findings on the reviewed codebase.

**`EXISTS (SELECT * …)` is not reported**: it returns no column, so `*` reads
none.

**Known noise:** an outer `SELECT TOP 10 * FROM (SELECT
...)` over a derived table that picks its own columns. It is reported;
suppress with `@CFLintIgnore SQL_SELECT_STAR` where that is the intent.

**Tests:** `TestSelectStarCatchesTopAndDistinct`, `TestSelectStarInExists`.

## GLOBAL_VAR: a tag function's first reference, wherever it is

**Decision:** in a tag function, read every place an expression is evaluated,
in source order: script blocks, `<cfset>`/`<cfif>`/`<cfelseif>`/`<cfreturn>`,
`#expr#` in any other CF tag's attributes, and `#expr#` in `<cfoutput>` text
(`globalVarTagPieces`). The rule reports a scope once per function, so which
reference comes first decides the line.

**Why:** that is where CFLint reports it. clif read only the first two, so a
function whose first `REQUEST.` sat in a `<cfqueryparam value="#...#">` was
reported at a later `<cfset>`, below the `@CFLintIgnore` written above the
query, and a function using a global only in an attribute or in output was
missed.

**Matched, and not matched:**

- **An argument's default is read**, as code of its function:
  `<cfargument default="#REQUEST.user.username#">` and
  `function f( u = request.user )`. The tag form was once left out only because
  CFLint does not report it. A script default used to count as the component
  body's, which hid the scope's uses in every other function.
- **A `#...#` holding double quotes inside a double-quoted attribute is
  read.** CFLint 1.5.17 misses `CGI` in
  `value="#listFindNoCase("off,on",CGI.HTTPS)#"` but reports it with single
  quotes inside, so its miss is its parser's, not the rule's. The code is
  valid CFML and the reference is real, so clif reports it (1 finding on the
  reviewed codebase that CI does not).
- **A `#...#` inside an HTML attribute in `<cfoutput>` is read.** CFLint
  1.5.17 reports `<cfoutput>#REQUEST.u#</cfoutput>` but not
  `<cfoutput><a href='#REQUEST.u#'>`. ColdFusion evaluates both, so clif
  reports both (2 findings on the reviewed codebase that CI does not). Like
  the quoting case, this follows the keep-it-wider choice made for
  AVOID_USING_CREATEOBJECT: where CFLint misses a real reference because of
  how it scans, clif does not copy the miss.

- **Each function is judged alone.** A scope the component's body used was once
  reported there only, and every function's use of it was not. The body of a tag
  component is read as a script component's is.

**Tests:** `TestGlobalVarReportsTheFirstReferenceInATagFunction`,
`TestGlobalVarReadsScriptDefaults`, `TestGlobalVarReadsATagComponentsBody`.

## UNUSED_PRIVATE_METHOD: overrides, mixins, subclasses and names in strings are used

**Decision:** a private method is not reported when (`rules_workspace.go`):

1. **An ancestor declares the same name.** The subclass's version overrides a
   hook the ancestor calls (`<cfreturn hook()>` in the base), and the call
   dispatches to it. Looked up through the extends chain with the workspace
   resolver, so a lint run without one (no workspace) still reports it.
2. **A template the component includes names it.** A mixin's code runs as
   the component's, so `<cfinclude template="svc-extra.cfm">` calling
   `helper()` uses it. Only the component's direct includes are read.
3. **A subclass names it.** CFML's `private` is open to subclasses. The
   pre-read that notes each file's includes also notes, by a byte scan, the
   last name of what it extends (`subclasses.go`); the files so found are
   parsed, and count only when their `extends` resolves to this component.
   They are read only when a method would otherwise be reported. A base with
   over 200 of them is taken to be used.
4. **A string names it**, alone or in a comma-separated list:
   `filters(through="requireAuth")`, `invoke(this, "save")`. A word in a
   sentence does not count.

**CFLint:** judges each file alone, so it reports both. clif departs from it
here on purpose: these were 7 findings on the reviewed codebase, all wrong,
and their fix (making the method public) would be the wrong change.

**Left as they are:** private methods that other components call (11 on the
reviewed codebase, such as API controllers' `callFunction`). The call cannot
work at runtime unless something unusual is going on, so the finding points
at a real question, even if "unused" is the wrong word for it.

**Tests:** `TestUnusedPrivateMethodSeesOverridesAndMixins`, `TestAPrivateMethodASubclassUsesIsUsed`, `TestCorrectCodeIsNotReported`.

## IMPLICIT_SCOPE and NO_DEFAULT_INSIDE_SWITCH use CFLint's messages

**Decision:** both rules now say what CFLint 1.5.17 says, word for word:
"Variable x referenced maybe implicit scope." and "Not having a Default
statement defined for a switch could pose potential issues." clif had its own
wording ("Variable x is not explicitly scoped.", "Switch statement has no
default case.").

**Why:** a baseline matches a finding by file, rule and message
(`report/suppressions.go`), so a baseline CFLint wrote never matched clif's
findings for these rules, and a report reads differently depending on the
engine. The cost runs the other way once: a baseline or known-issues report
clif wrote before this change holds the old wording and must be regenerated.

**Test:** `TestMessagesMatchCFLint`.

## NO_DEFAULT_INSIDE_SWITCH: the line stays on the switch

**Decision:** unchanged. clif reports the `switch` (or `<cfswitch>`) line.

**CFLint:** reports the same line for `<cfswitch>` and for a `switch` in a
script component, but for a `switch` inside a `<cfscript>` block it reports
the line after the `switch` keyword, whatever is there: the first `case`, the
`{`, or a blank line. That is an off-by-one in how CFLint maps lines in a
`<cfscript>` block (its other rules there report the right line), so clif
does not copy it. An `@CFLintIgnore` for this rule inside `<cfscript>` may
therefore need to sit one line differently for the two engines.

## MISSING_VAR: a function writing a page variable is reported

**Decision:** keep reporting it. When a function in a `.cfm` assigns a name
the template also sets at page level (`tempColspan = args.colspan;` in a UDF
of a report page), clif reports MISSING_VAR; CFLint 1.5.17 does not. The
function silently writes the page's variable, which is what the rule exists
to catch; where that is intended, `variables.tempColspan` says so.

## IF_WITHOUT_BRACES: clif's own rule

**Decision:** added at the user's request (2026-11-30). A script `if (...)`,
`else if (...)` or Lucee's `elseif (...)` whose body is a single statement
rather than a `{ ... }` block is reported at its keyword, as a WARNING. A
second statement added under such an `if` later runs whatever the condition,
while the indentation says it is guarded. Tag `<cfif>` is not affected (it
always has a body), nor is a bare `else`, which was not asked for; that would
be a small extension of the same check.

**CFLint:** has no such rule, so a project running CFLint in CI never sees
these. Like any rule, it runs where no includes list is set; a project with
one (a `.cflintrc` or `linting.includes`) turns it on in `linting.rules`.
On the reviewed codebase it reports 137 findings; a sample of them were all
genuine single-statement bodies.

**Test:** `TestIfWithoutBraces`.

## INVALID_SOURCE_CHARACTER: clif's own rule

**Decision:** added at the user's request (2026-11-30), in
`rules_source_chars.go`. Each NUL byte, and each other C0 control character
but tab, line feed, form feed and carriage return (`lex.IsStrayControl`), in a
`.cfm` or `.cfc` file is reported at its own line and column, as an ERROR,
with how to write it as an escape: "NUL byte (U+0000) in source; write it as
an escape (\u0000 in JavaScript, Chr(0) in CFML)." A line reports at most
three; the third says how many more the line holds, so a line of pasted
binary does not report every byte. Sonar files it as RELIABILITY, beside
PARSE_ERROR.

**Why:** a page held two raw NULs inside JavaScript strings, written by an
editor where the code meant `\u0000`. The grammar then reported one parse
error at the enclosing `<script>`, a thousand lines above them, `file` called
the page "data" and git treated it as binary; it took a bisect to find. ERROR
because the file stops parsing and tools stop treating it as text.

**CFLint:** has no such rule. Like IF_WITHOUT_BRACES and
UNSCOPED_REQUEST_VARIABLE it runs where no includes list is set; a project
with one (a `.cflintrc` or `linting.includes`) turns it on in `linting.rules`.
It is not Experimental, so an includes list naming it turns it on too.

**Test:** `TestInvalidSourceCharacter`, `TestInvalidSourceCharacterIsReliability`.

## PARSE_ERROR ignores the HTML

**Decision:** a tag file that fails the grammar is parsed again with its HTML
blanked (`blankHTML`), and only what fails then is reported. CF tags, custom
tags of an imported prefix, comments and the `#...#` the engine evaluates stay.
A file holding a stray control character keeps its first errors (below).
`clif scan` reports the grammar's errors as they are.

**Why:** the grammar reads HTML, which neither engine does. All 36 findings on
MasaCMS were in pages that run: JavaScript with no `<script>` tag, `<#tag()#>`,
a quote closed in a `<cfif>`, typos such as `cl<ass=`. Only a file that fails
is parsed twice.

**Test:** `TestParseErrorIgnoresHTML`.

## PARSE_ERROR reads CFScript

**Decision:** each CFScript part of a file (a `<cfscript>` body, a script
component) is parsed with the CFScript grammar and its errors are reported,
as `clif scan` does.

**Why:** the CFML grammar holds script as plain text, so `x = = 1;` in a
script component was reported by CFLint and not natively. On MasaCMS,
ContentBox, Wheels, FW/1, ColdBox and TestBox it adds errors in two files
only (a missing comma, and a code template with placeholders). It costs a
parse of the script by the CFScript grammar (`FileContext.ScriptTree`, shared
with the taint rules), a fifth of a lint's CPU over four of them.

**Test:** `TestParseErrorReadsScript`.

## PARSE_ERROR names a stray control character

**Decision:** when a file with a parse error holds a NUL or another stray
control character (`lex.StrayControlHint`), PARSE_ERROR's message says where
the first one is: "Unable to parse CFML syntax: the file contains a NUL byte
(U+0000) at line 5, column 12." The finding stays where the grammar put the
error. `clif scan` and the editor's parse diagnostics add the same clause to
theirs. CFLint's message is "Unable to parse CFML syntax." alone, which a file
with no such character keeps word for word.

**Why:** the grammar reports a NUL inside a JavaScript string at the
`<script>` holding it, often a thousand lines up, so the error itself does
not lead to the byte. The file is read for one only once an error is being
reported, so a clean file pays nothing.

**Test:** `TestParseErrorNamesAStrayControlCharacter`.

## A bare carriage return ends a line

**Decision:** the native engine reads each file with every bare CR made a
line feed (`normalizeLineBreaks` in `native.go`, over
`lex.NormalizeLineBreaks`), before any rule, the suppression comments or the
line count see it, and so do the FileContexts the workspace rules build for an
included template or an ancestor. Offsets are unchanged; a CRLF stays one
line break.

**CFLint:** counts lines on CR as well, and the LSP ends a line at `\r`,
`\n` or `\r\n`. The parser, the server and `clif scan` already read text
this way; only the lint engine took the raw bytes, so a classic-Mac file was
one line, every finding on line 1, and the length rules saw one line.

**Test:** `TestABareCarriageReturnEndsALine`, `TestNormalizeLineBreaksLeavesCRLFUncopied`.

## IMPLICIT_STRUCT_CREATION: ancestors and included templates initialize too

**Decision:** with the workspace resolver, a name is also initialized for a
file when (`rules_implicit_struct_workspace.go`):

1. **An ancestor component initializes it** (its pseudo-constructor, a
   `variables.x = ...` in any of its methods, a `<cfproperty>`), up to five
   levels of `extends`. A test probe extending a config component whose
   `init()` creates `VARIABLES._config` may write `VARIABLES._config.dir`.
2. **A template the file includes sets it**, two levels of includes deep: a
   mixin including a data template that sets `VARIABLES.snippets = {...}`.
3. **For a template, a template including it sets it**, as IMPLICIT_SCOPE
   already reads includers.

The order is not checked: an ancestor's `init()` may run after the child's
method, an include after the write. CFLint judges each file alone and reports
all of these. Without a resolver (a file linted alone) the rule reports as
before.

**Test:** `TestImplicitStructSeesAncestorsAndIncludes`.
## UNSCOPED_REQUEST_VARIABLE: what searchImplicitScopes=false breaks

**Decision:** clif's own rule (`rules_unscoped_request.go`), for `.cfm` pages.
Adobe ColdFusion's `searchImplicitScopes=false`, the default since the 2024
updates, stops an unscoped name from finding the URL, FORM, CGI, COOKIE and
CLIENT scopes. The rule reports, for a name the page receives in the request:

- an unscoped `<cfparam name="x">` / `param x` when x is then read with no
  write that always runs first: the default silently replaces the request
  value. Not when the default reads the same name from URL or FORM
  (`default="#URL.x#"`).
- an unscoped `isDefined("x")`, which stops seeing the request value.
- an unscoped read of x with no write that always runs first: it throws.

"Receives" needs evidence: the page reads URL.x or FORM.x; x is a CGI
variable; or, with the workspace resolver, a link or redirect to the page
sends `x=`, or a form posting to it has a field x (an index built once per
resolver). A write counts only if it always runs before the read: not inside
an if branch, loop, case or catch the read is not also in, except that a
name every branch of an if/elseif/else chain writes is written after the
chain.

Found on the reviewed codebase: a reconciliation page whose post-back would
lose its lock batch, and a notification page that would drop a flag its
delete link sends, both since fixed there.

**Test:** `TestUnscopedRequestVariable`.

## IMPLICIT_SCOPE: custom tag attributes are read

**Decision:** the `#...#` in the attributes of a custom tag the template
imports (`<cfimport prefix="ui">` ... `<ui:hidden value="#batch#">`), or one
whose prefix the config names, are read as code wherever the tag stands, as
ColdFusion evaluates them. They were read only inside `<cfoutput>`.

**Effect:** on the reviewed codebase IMPLICIT_SCOPE went from 0 to 105
findings, CFLint reporting none of them. The ones checked were real: pages
passing `orientation="#orientation#"` where only `FORM.orientation` is set,
which throws once `searchImplicitScopes` is false, and a value whose only
assignment is commented out.

### Refinements after the first triage

Agents triaging the rule's findings on the reviewed codebase found these
false positives, now fixed (TestUnscopedRequestVariable covers each):

- **A comment inside a tag's attributes was read as code.** `<ui:x <!---
  value="#y#" --->>` reported y; attribute text is now read with its CFML
  comments blanked (IMPLICIT_SCOPE too).
- **A `<cfswitch>` with a `<cfdefaultcase>` writing a name in every case** now
  writes it after the switch, as an if/elseif/else chain does.
- **`VARIABLES[i] = ...` in a `<cfloop list="a,b" index="i">` over a literal
  list** writes each name in the list, where the loop starts (IMPLICIT_SCOPE
  too): custom tags copy their saved settings this way.
- **A write taking the request value itself** (`x = FORM.x`, `x = URL.x`),
  however guarded, counts as the page handling it.
- **A control's `id` is a submitted field only when the control submits it.**
  Form fields are now an HTML control's `name`, a custom tag's `fieldname`,
  or its `id` only when its template defaults `fieldName` to the id; a focus
  button's id no longer counts.
- **A read inside a `<cfloop query>` is the query's column,** not the request
  value of the same name.

On the reviewed codebase the two rules' findings went from 204 to 116, with
every finding the agents confirmed and fixed still reported.

Left as it is: a write under the same condition as the read (the page sets x
under `StructKeyExists(URL,"x")` and reads it under the same test) still
reports, as the check is not path-sensitive.

### Refinements after the second triage

The triage of two more projects found these, now fixed (TestUnscopedRequestVariable
covers each, and removing any one fix fails it):

- **A write through the variables scope was not a write.** `<cfset
  VARIABLES.ttdate = CreateDate(...)>` followed by `#ttdate#` reported ttdate;
  IMPLICIT_SCOPE escaped it only because it skips any name the file ever
  writes as `variables.x`. `variables.x =`, `variables["x"] =` and
  `variables[key] =` (for each literal the page assigns key: `<cfset outerLoop
  = "prdNo">`) now count as writes where they stand (IMPLICIT_SCOPE too). A
  write inside a `<cffunction>` does not, as it runs only when called.
- **A `<cfloop list="#fields#">` over a list held in a variable** writes each
  name of every literal the page assigns that variable, as a literal list does.
- **The query-loop exemption was too wide.** Every unscoped read inside a
  `<cfloop query>`/`<cfoutput query>` was taken for a column. When every
  `<cfquery>` of that name in the page has a SELECT list clif can read (no
  `*`, no `#...#`, no CFML tag in it; DISTINCT, TOP and table prefixes
  allowed), only its columns (alias, or the name without its table) are
  exempt. A real case: a page looping over `SELECT DISTINCT st.sub_code, ...`
  read `Trim(stud_code)` inside the loop, which no column supplies, so it was
  the posted `FORM.stud_code`, and threw once `searchImplicitScopes` was false.
  IMPLICIT_SCOPE reads the loop the same way.

On the project triaged, the two rules' findings went from 26 to 6; nine other
projects saw no change.

- **A function's own names are not request values.** Inside a `<cffunction>`
  in a template, an unscoped read of a name the function declares with `var`
  or as a `<cfargument>` is the function's own; a page-level field of the same
  name (a file input `keystoreFile`, say) no longer makes it a request read.
  Test: the `funclocal.cfm` case in `TestUnscopedRequestVariable`.

## No hardcoded `regexp` in the parser, scanner, resolver, formatter, or linter

**Decision:** production code across `internal/` and `cmd/` does not use
`regexp` for fixed-syntax scanning, matching, or parsing. Hand-written byte
scanners (using `internal/lex` and `parser.IndexFoldFrom`) are used instead.
`regexp` is reserved strictly for user-supplied patterns from configuration or
CFML source:

- `internal/lint/rc.go` (`.cflintrc` `excludes` file patterns)
- `internal/lint/rules_queryparam.go` (`QueryParamChecker` `allowVar`/`allowLine`)
- `internal/parser/ast.go` (`.clif.json` `componentResolvers` regex matches)
- `internal/parser/mapping_sources.go` (evaluating CFML `reReplace`/`reReplaceNoCase`)
- `internal/resolve/di.go` (DI `transientPattern`/`singletonPattern`)

**Why:** Go's `regexp` engine adds avoidable per-byte scanning and compilation
overhead on large codebases, carries subtle Unicode case-folding behaviour
under `(?i)` (`ſ`/`K`) that CFML identifiers do not have, and obscures simple
lexical rules behind dense patterns. Hand-written scanners are faster,
predictable, allocation-light, and easier to audit alongside the rest of the
parser and linter.

**Test:** `TestNoHardcodedRegexpInProductionCode` (`internal/lint/no_regexp_test.go`)
walks `internal/` and `cmd/` and fails if any non-test file outside the allowlist
imports `"regexp"`. `TestDirectScansMatchTheRegexpsTheyReplaced` and
`TestVariablesWritesMatchesTheRegexpItReplaced` hold the non-trivial scanners
against the patterns they replaced on randomized inputs.

## CLOSURE_IN_TAG_CODE: clif's own rule

**Decision:** added at the user's request (2026-12-08), in
`rules_closure_boundary.go`. Each anonymous `function (...) {...}` closure in a
tag-based file, in a CF tag's expression or a `<cfscript>` block, is reported
at its `function` keyword as a WARNING, unless the tag or block holding it ends
within the file's first 4096 characters (counted as Java counts them, in
UTF-16 units). Sonar files it as RELIABILITY.

**Why:** Adobe ColdFusion 2025 (hf-14; `cfcompile` and run time) fails to
compile valid code when its parser's 4096-character buffer refills inside such
a closure. Where the refill falls in the closure decides the error: in the
parameter list, "Invalid construct: Either argument or name is missing."; in
the `) />` after it, "Invalid CFML construct found on line N"; in the
`</cfscript>` after one, "Context validation error for the cfscript tag."
Shifting the closure by one character compiles it. In a 1 MB CFC with twenty
such closures, commits that changed nothing near them failed the build and a
comment edit "fixed" it. The refill points depend on everything above the
closure, not on fixed offsets (blanking earlier code moved them), so the rule
cannot tell a closure that fails today from one that will after the next
edit: it reports them all. Measured with one-function repro files:

| Form | Fails at some alignment |
|---|---|
| closure in a tag `<cfset>` (`.cfc` and `.cfm`, function call or member call) | yes |
| closure in a `<cfscript>` block of a tag-based file | yes |
| arrow function `(a, b) => a - b` in a tag `<cfset>` | no |
| closure in a script component | no |
| JavaScript `function (` in a `<script>` | no |
| a named function passed instead (`ArraySort(keys, VARIABLES.cmp)`) | no |

**CFLint:** has no such rule. It runs where no includes list is set; a
project with one turns it on in `linting.rules`. It is not Experimental, so an
includes list naming it turns it on too.

**Lucee:** not affected, so a project whose `.clif.json` sets `cfmlEngine` to
`lucee` gets no findings. The engine reaches the rule as
`FileContext.CFMLEngine`, set by `AttachCFMLEngine` wherever the linter is
built from a `.clif.json` (the CLI's lint, check and MCP paths and the
language server). Unset is treated as Adobe, since a project that does not
say which engine it runs on may be on it.

**Test:** `TestClosureInTagCode`, `TestClosureInTagCodeCountsJavaCharacters`,
`TestClosureInTagCodeFollowsCFMLEngine`.

## UNRESOLVED: clif's own rule, opt-in

**Decision:** added at the user's request (2026-12-08), in
`rules_unresolved.go`. Each call `clif unresolved` reports for a file is a
lint finding, at the method it calls, with the known-issues report's message
(`call (reason)`), as a WARNING; Sonar files it as RELIABILITY. The rule is
`OptIn`: it runs only where the lint config names it, in an includes list
(`.cflintrc`, `linting.includes`) or in `linting.rules`. With no includes list
every other rule runs; this one does not.

**Why opt-in:** resolving a call reads the whole workspace. On the command
line that is an index of every CFML file under the workspace folders, built
the first time the rule runs (`lintUnresolved` in `cmd/clif/unresolved.go`);
a project that never names the rule pays nothing, and one that has never
looked at its unresolved report would otherwise get thousands of findings
from an upgrade. In the editor the rule reuses the session's resolver and
reports nothing until the workspace walk has indexed it.

**How:** `internal/lint` does not resolve anything itself. The caller attaches
a check (`AttachUnresolvedChecker`), `unresolved.LintChecker`, which runs the
same per-file classification as `unresolved.Scan` (`checkContent`); the lint
engine then applies `@CFLintIgnore UNRESOLVED`, severity overrides,
`excludeFiles` and baselines as for any rule.

**Differences from `clif unresolved`:** the editor's index holds the
workspace's components, as its other features use it; the command line's,
every CFML file, as `clif unresolved` does. Calls `clif unresolved` leaves
open until the whole scan has run are settled per file against the complete
index; `TestLintCheckerMatchesScan` holds the two to the same findings.

## SQL_SEMICOLON and SQL_COMMENT: clif's own query-syntax rules

**Decision:** added at the user's request (2026-12-11), in
`rules_query_syntax.go`. Both rules share a single per-file SQL query scan
cached on `FileContext` (`querySyntaxAnalysis`), covering `<cfquery>` bodies
(including `dbtype="query"`) and script `queryExecute()` / `setSQL()` SQL
string arguments (positional or named `sql =`, including `&`-concatenated
literals). Both report at `WARNING` severity.

- **`SQL_SEMICOLON`**: reports each `;` in SQL outside SQL string literals
  (`'...'`), quoted identifiers (`"..."`, `` `...` ``), SQL comments, CFML
  comments (`<!--- --->`), embedded `<cf...>` tags, and `#expr#`
  interpolations.
- **`SQL_COMMENT`**: reports each `--` line comment and `/* ... */` block
  comment in SQL outside those same safe contexts, recommending CFML comments
  (`<!--- --->`) instead.
- **`SQL_ALLOWED_KEYWORD`**: reports each SQL statement (excluding
  `dbtype="query"`) whose leading keyword is rejected by Adobe ColdFusion's
  Allowed SQL validation (CF 2025 U15 / CF 2023 U27, APSB26-192) when any
  option is unticked (anything outside `SELECT`, `INSERT`, `UPDATE`, `DELETE`,
  `CREATE`, `DROP`, `ALTER`, `GRANT`, `REVOKE`, `EXEC`/`EXECUTE`, `WITH`, `(`,
  `{call`, leading `#...#`, and first-statement `<cfif>` branch artefacts).
- **`SQL_MUTATION_WITHOUT_WHERE`**: reports `UPDATE` and `DELETE` statements
  that have no top-level (`parenDepth == 0`) `WHERE` clause.
- **`SQL_NOLOCK_HINT`**: reports `NOLOCK` table hints inside parentheses
  (`WITH (NOLOCK)`, `(NOLOCK)`, `WITH (..., NOLOCK)`) in SQL queries
  (excluding `dbtype="query"`).

**CFLint:** has no such rules. Like `IF_WITHOUT_BRACES`,
`INVALID_SOURCE_CHARACTER`, and `CLOSURE_IN_TAG_CODE`, they run where no
includes list is set; a project with one turns them on in `linting.rules` or
its includes list.

**Test:** `TestSQLSemicolon_*`, `TestSQLComment_*`,
`TestQuerySyntaxRules_SuppressedByCFLintIgnore` (`rules_query_syntax_test.go`).

## Tag-shaped text inside string literals is never linted as a CF tag

**Decision:** fixed (2026-12-11) in `internal/parser/cf_tags.go`,
`internal/parser/tag_ends.go`, `internal/parser/tagstructure.go`,
`internal/lint/engine.go`, and the script-function guards in `rules_scope.go`,
`rules_unused.go`, `rules_implicit_struct.go`, and `rules_naming.go`.

**Why:** `parser.CFTags(content, names...)` previously stepped by 1 byte
(`pos = i + 1`) when a `<cf...>` tag's name was not in `names`, so a filtered
scan like `CFTags(body, outputBindingTagNames...)` walked straight into
`<cfset var content = '<cfquery name="q" ...>SELECT 1</cfquery>' />` and
matched `<cfquery name="q">` as a real tag, firing a false `MISSING_VAR` (and
any other tag-based rule) where CFLint did not. `CFTags` also walked into
`<cfscript>...</cfscript>` bodies, `fc.Tags()` scanned pure script files as
tag markup, and several per-function lint passes called `CFTags(body, ...)`
even on script functions (`span.Params >= 0`). In addition, `tagEnds.hashAware`
and `tagStartOutsideQuotes` missed `#...#` expressions containing quotes when a
`>` appeared earlier in the same string literal.

**Fix:** `parser.CFTags` now advances past every `<cf...>` tag via `tagEnd`
regardless of `names` and skips `<cfscript>...</cfscript>` bodies via
`cfscriptClose`; `tagEnds.hashAware` and `tagStartOutsideQuotes` handle `#...#`
expressions inside quoted strings even after a `>`; `fc.Tags()` only scans
`RegionTag` regions for script files; and per-function tag scans run only for
tag functions (`span.Params < 0`).

**Test:** `TestCFTagsSkipsOtherCFTagsAndCFScriptBodies` (`cf_tags_test.go`),
`TestTagsInsideStringLiteralsAreNotLintedAsTags` and
`TestRealCFQueryWithoutVarStillFlagsMissingVar` (`rules_tag_in_string_test.go`).

## INSECURE_APP_SETTINGS and INSECURE_COOKIE: missing cookie attributes

**Rules:** `INSECURE_APP_SETTINGS`, `INSECURE_COOKIE` (`OptIn: true`, `rules_security_extra.go`).

**Decision:**
- `INSECURE_APP_SETTINGS` reports once per `Application.cfc` when `this.sessionManagement = true` omits any of `this.sessionCookie` `httpOnly`, `secure`, or `sameSite`. When a workspace resolver is attached it walks the `extends` chain so inherited `sessionCookie` settings satisfy the check, and dynamic `this.sessionCookie = expr` assignments stay quiet. The message notes that server-level settings may cover it.
- `INSECURE_COOKIE` flags `<cfcookie>` tags missing `sameSite` (in addition to `httpOnly` and `secure`), skipping cookie deletions (`expires="now"`) and keeping dynamic attribute expressions (`secure="#x#"`, `sameSite="#y#"`) quiet.

**Tests:** `TestSecurityGap_InsecureCookieSameSiteAndDynamic`, `TestSecurityGap_InsecureAppSettingsMissingSessionCookie`, `TestSecurityGap_InsecureAppSettingsInheritedSessionCookie`.

## HARDCODED_PERMISSION: config-driven literal permission review

**Rule:** `HARDCODED_PERMISSION` (`OptIn: true`, `DefaultSeverity: "WARNING"`, `rules_security_gaps.go`).

**Decision:** Flags a variable assigned only literal values and passed (`#var#`) to a configured tag/attribute pair (`HardcodedPermissionChecker.attributes`, formatted as `tag@attr` with optional `*` suffix wildcard on the tag name). With no attributes configured, the rule is off. Any non-literal assignment or tag output binding to the variable suppresses the finding; permission checks elsewhere on the page do not, and the message is worded as a review prompt.

**Test:** `TestSecurityGap_HardcodedPermission`.

## SECRET_IN_FORM_VALUE: secrets pre-populated in HTML form inputs

**Rule:** `SECRET_IN_FORM_VALUE` (`OptIn: true`, `DefaultSeverity: "WARNING"`, `rules_security_gaps.go`).

**Decision:** Flags `<input type="password">` (and `<cfinput>`) whose `value` attribute contains a dynamic `#...#` expression at `WARNING` severity, and hidden/text inputs whose `value` expression references a secret-like identifier (`looksLikeSecretName` plus `token`) at `INFO` severity. CSRF/XSRF/anti-forgery/nonce tokens (in either the input's `name`/`id` or the value expression) are excluded.

**Test:** `TestSecurityGap_SecretInFormValue`.

## WINDOW_OPEN_NO_NOOPENER: reverse tabnabbing in `<script>` blocks

**Rule:** `WINDOW_OPEN_NO_NOOPENER` (`OptIn: true`, `DefaultSeverity: "WARNING"`, `rules_security_gaps.go`).

**Decision:** Scans inline JavaScript `<script>` blocks (ignoring `<script src="...">` and non-JS script types) for `window.open(...)` calls whose `windowFeatures` argument lacks `noopener` or `noreferrer`. Same-origin string literals (relative paths, `about:blank`, empty strings) and calls whose return value is consumed (assigned, returned, chained with `.focus()`, etc., since `noopener` makes the return value `null`) are skipped.

**Test:** `TestSecurityGap_WindowOpenNoNoopener`.

## SSRF_CFHTTP and SSRF_CFHTTP_ARG: function arguments and dynamic dispatch

**Rules:** `SSRF_CFHTTP` (`OptIn: true`, `ERROR`), `SSRF_CFHTTP_ARG` (`OptIn: true`, `WARNING`, `rules_security_extra.go`, `rules_security_taint.go`).

**Decision:**
- Only flags `<cfhttp url>` / `cfhttp(url=...)` when the tainted or argument-derived value can control the URL's scheme or host. A fixed literal `http://<host>/` or `https://<host>/` prefix before the first interpolation/concatenation is not flagged.
- Intra-procedural taint tracking (`rules_security_taint.go`) propagates `arguments.<name>` and declared parameter names through local variables (up to 3 hops).
- `SSRF_CFHTTP` flags direct request taint (`url.`/`form.`/`cookie.`/`cgi.`), `access="remote"` function arguments, and `public` function arguments in components matching `SSRFChecker.requestReachableComponents` (glob patterns for dynamic-dispatch endpoints).
- `SSRF_CFHTTP_ARG` (`OptIn: true`, `WARNING`) flags `public` function arguments controlling `<cfhttp>` scheme/host in components not listed in `requestReachableComponents` (excluding `private` functions), keeping `SSRF_CFHTTP` quiet on internal payment/API clients while allowing security audits to review them. Cross-file `argumentCollection` forwarding is not traced automatically; list dynamic-dispatch components in `SSRFChecker.requestReachableComponents` instead.

**Test:** `TestSecurityGap_SSRFArgumentFlow`.

## XSS_UNESCAPED_OUTPUT partial masking, XSS_WRONG_ENCODING_CONTEXT, and LEGACY_XSS_ENCODER

**Rules:** `XSS_UNESCAPED_OUTPUT` (`OptIn: true`, `ERROR`), `XSS_WRONG_ENCODING_CONTEXT` (`OptIn: true`, `WARNING`), `LEGACY_XSS_ENCODER` (`OptIn: true`, `INFO`) (`rules_security.go`, `rules_security_xss.go`).

**Decision:**
- `XSS_UNESCAPED_OUTPUT` (and other safe-wrapper sinks) now masks balanced safe-wrapper call spans (`maskSafeWrapperCalls`) instead of suppressing the whole expression whenever any wrapper appears, so `#encodeForHTML(url.a) & url.b#` still flags `url.b`.
- `XSS_WRONG_ENCODING_CONTEXT` walks `<cfoutput>` bodies tracking `<script>`, `<style>`, `on*` event handler attributes, `style` attributes, URL query parameters (`href`/`src`/`action`/`formaction` after `?`), unquoted/single-quoted HTML attributes, and HTML body, flagging mismatched ESAPI/legacy encoders (e.g. `encodeForHTML` inside `<script>`, `onclick`, URL query parameters, or unquoted attributes; `htmlEditFormat` in single-quoted attributes; `encodeForJavaScript` in HTML body/URL/CSS). Double-quoted HTML attributes using `encodeForHTML` and `<script>` URL literals using `encodeForURL` remain quiet.
- `LEGACY_XSS_ENCODER` (`INFO`) flags `htmlEditFormat`, `htmlCodeFormat`, `jsStringFormat`, and `urlEncodedFormat` in favor of ESAPI `encodeFor*` equivalents as a separate opt-in migration rule.

**Tests:** `TestSecurityGap_XSSPartialExpressionMasking`, `TestSecurityGap_XSSWrongEncodingContext`, `TestSecurityGap_LegacyXSSEncoder`.

## CSRF_MISSING_TOKEN and CSRF_MISSING_FORM_TOKEN: opt-in CSRF verification heuristics

**Rules:** `CSRF_MISSING_TOKEN` (`OptIn: true`, `DefaultSeverity: "WARNING"`), `CSRF_MISSING_FORM_TOKEN` (`OptIn: true`, `DefaultSeverity: "INFO"`) (`rules_security_csrf.go`, marked `SECURITY` in `report/sonar.go`).

**Decision:**
- Off by default because many applications enforce CSRF protection centrally (interceptors, web-application firewalls, or base controllers).
- `CSRF_MISSING_TOKEN` flags state-changing entry points without a CSRF token check in reach: ColdBox handler actions restricted to POST/PUT/PATCH/DELETE via `this.allowedMethods`, Wheels controller actions verified for POST/PUT/PATCH/DELETE via `verifies()`, `remote` functions that perform a state-changing write or lack a read-only name prefix (`get`/`list`/`find`/etc.), and `.cfm` templates that process `form.` or mutating `cgi.request_method` alongside a state-changing write (`<cfquery>`/`queryExecute` DML, mutating `<cffile>`/`file*`, `entitySave`/`entityDelete`, `ormFlush`).
- Recognizes built-in `csrfVerifyToken()`, `cbcsrf` (`verifycsrf` component/function annotations, `csrfVerify()`, `cbcsrf.verify()`, and `enableAutoVerifier: true` in `config/ColdBox.cfc`), ColdBox `preHandler` verifiers, Wheels `protectFromForgery()` (in `config()` or parent `controllers/Controller.cfc`), and configurable `CSRFChecker.verifiers` / `CSRFChecker.globalProtection`.
- `CSRF_MISSING_FORM_TOKEN` flags HTML `<form>` and `<cfform>` tags with an explicit mutating `method` (`POST`/`PUT`/`PATCH`/`DELETE`) whose body contains no CSRF token helper (`csrfGenerateToken()`, `csrf()`, `csrfField()`, `csrfToken()`, `authenticityTokenField()`, or `CSRFChecker.formHelpers`) and no CSRF-named `<input>`.

**Tests:** `TestCSRFMissingToken_ColdBoxAllowedMethods`, `TestCSRFMissingToken_WheelsController`, `TestCSRFMissingToken_RemoteFunctionsAndCustomVerifier`, `TestCSRFMissingToken_MutatingCFM`, `TestCSRFMissingFormToken`.

## MISSING_VAR: callbacks, params, and more tags that set a variable

**Decision:** a write in the body of a callback passed to a call is reported, as one
in `var f = function(){ x = 1; }` already was. It was read as a named argument of the
call. An unscoped `param` in a function is reported
too (it sets the variables scope), unless it names an argument, and
`scriptTagOutputAttrs` has the tags it lacked.

**Effect:** over seven open-source projects, about 380 findings more (250 of them
in Lucee's tests, most of the rest variables a BDD spec shares between its
callbacks), and about 265 fewer `IMPLICIT_SCOPE`, which took those names for set
nowhere.

**Tests:** `TestAWriteInACallbackIsAWrite`, `TestAParamInAFunctionIsAWrite`,
`TestTagsThatSetAVariable`.

## UNSCOPED_ARGUMENT, UNSCOPED_VARIABLE, UNSCOPED_QUERY_COLUMN, UNSCOPED_LOCAL

**Rules:** clif's own, `OptIn: true`, `INFO` (`rules_unscoped.go`). They report a
name used without its scope where the file shows which scope it has.

**Decision:**
- They are rules of their own, not more of `IMPLICIT_SCOPE` and `MISSING_VAR`, whose
  baselines would not hold these.
- One rule for each scope, so a project can ask for `arguments.` and not `local.`.
- Off by default: with all four on, MasaCMS has about 7,400 findings, 5,300 of them
  `UNSCOPED_LOCAL`.
- A write to an argument is reported here as well as by `ARG_VAR_CONFLICT`, so that
  `UNSCOPED_ARGUMENT` alone holds a project to explicit argument references. A write
  to a shared variable is too, as `MISSING_VAR` leaves it out; one with no `var` is
  `MISSING_VAR`'s.
- The expressions of a tag function's `<cfif>`, `<cfreturn>`, `#...#` and query
  bodies are read.
- In a query loop whose columns cannot be read, a name counts as a column only when
  nothing else sets it: not the function, the page, or a template it includes or
  that includes it.
- A component's shared variables are its own and those of the components it extends,
  used in a function or in the component's body.
- Uses in a closure are left out: `arguments` and `local` there are the closure's.

**Tests:** `TestUnscopedRules`, `TestUnscopedVariableKnowsTheParents`.

## Names bound without an assignment, and names only read in odd places

**Rules:** `IMPLICIT_STRUCT_CREATION`, `UNUSED_LOCAL_VARIABLE`, `IMPLICIT_SCOPE`.

**Decision:**
- A closure's or arrow's parameters, a catch's variable, a `for (x in y)` variable, `arguments.x = …` and the output of a tag written in script (`cfhttp(result="res")`) all make a name (`collectBoundNames`).
- Reading the `local` scope as a whole (`return local`, `argumentCollection=local`, `local[key]`) reads every local in the function. `local.x` reads one.
- `ok ? x : 0` and `case x:` read `x`; `{ x : 0 }` and `f(x : 0)` do not (`namesBeforeColon`).
- The strings given to `isDefined`, `evaluate`, `precisionEvaluate`, `iif` and `de` are read as expressions. Other strings are not.
- The first name in `catch (NotFound e)` is a type.

**CFLint:** reports most of these; clif departs on purpose, as nothing in the code needs changing.

**Left as they are:** names a framework injects (`rc`, `prc`) are still implicit, and unused arguments of lifecycle methods are still reported.

**Tests:** `TestCorrectCodeIsNotReported`, `TestACatchTypeIsNotAVariable`.

## FUNCTION_NAME_COLLISION and QUERYNEW_DATATYPE: what is not a mistake

**Decision:** the engine calls `onSessionStart`, `onError` and the other lifecycle methods by name, so declaring one is not a collision (`specialPrivateMethods`). `queryNew("")` has no columns to give types to, and `queryNew([{…}])` takes them from its rows. A column list in a variable is still reported.

**Test:** `TestCorrectCodeIsNotReported`.

## Security rules: a string's text is not code

**Decision:**
- Only code can read untrusted input: an attribute's or a string's plain text is blanked before looking for `form.x`, and what is between `#…#` is kept (`codeOfExpr`, `codeOfText`, `findTaintedAttr`). `<cfinclude template="form.cfm">` is quiet and `template="#form.page#"` is not.
- `evaluate`, `iif` and `de` run their strings, so for them the text counts as well (`findTaintedCode`).
- `INSECURE_COOKIE` does not call an attribute missing when the tag has an `attributeCollection`. One written on the tag and turned off is still reported.
- `HARDCODED_SECRET` skips a name that says something about a secret (`passwordRegex`, `forgotPasswordFormClass`; `describesSecret`) and the values `true` and `false`.

**Test:** `TestCorrectCodeIsNotReported`.

## Every rule about a call or a tag reads every form it is written in

**Decision:**
- A rule about a function call uses `FileContext.CodeCalls` (or `untrustedCalls`), not a scanner of its own over the script regions: it covers script, `<cfset>`/`<cfif>`/`<cfreturn>`, tag attributes, strings, and the text of `<cfoutput>`, `<cfquery>` and `<cfmail>`.
- A rule about a tag's attributes uses `tagUses`, which gives `<cfcookie …>`, `cfcookie(…)` and the statement `cookie name=…;` alike. A new tag's statement form is added to `statementTags`.
- `form["x"]`, `url[key]` and the listed `cgi` fields by key are untrusted (`bracketRef`).
- `QUERYPARAM_REQ` reads the SQL argument, first or `sql=`, and each part joined with `&`; a part that is no string is judged as `#x#` is. SQL first put in a variable is not followed.
- `HARDCODED_SECRET` reads struct keys and named arguments, except values with a space (labels and messages under such keys) and placeholders a build fills in (`@x@`, `${X}`).

**Left as they are:** Lucee's `dump()` is not reported, as components declare methods of that name; output written by `cfquery( … ) { writeOutput( "… #x#" ); }` is not read as SQL.

**Tests:** `TestAMistakeIsReportedInEveryForm`, `TestTheSQLOfACallKeepsItsPlace`, `TestACallIsReportedOnce`.

## ARG_VAR_CONFLICT: setting a key of an argument is no conflict

**Decision:** `prc.title = 1`, `prc[ "k" ] = 1` and `<cfquery name="prc.rows">` use the argument `prc` and make no variable, so they are not reported, whatever the argument is called and whichever framework runs the code (#848: every ColdBox handler sets keys of `prc`). A write to the name itself (`prc = {}`, `prc &= "x"`, a loop's variable) and `var prc` are. CFLint reports both.

**Test:** `TestSettingAKeyOfAnArgumentIsNoConflict`.

## MISSING_VAR: ColdBox configuration makes its settings unscoped

**Decision:** an unscoped name that `configure()` sets to a struct or an array is not reported, in `ModuleConfig.cfc`, `ColdBox.cfc`, `WireBox.cfc`, `CacheBox.cfc` and `LogBox.cfc`, nor what the file's other functions then change in it. ColdBox reads the settings out of the component's variables scope, and its documentation writes them this way; a `var` would lose them. Any name counts, as modules read their own from there. A name set to anything else (`total = 1`) is still reported.

**Test:** `TestColdBoxSettingsNeedNoVar`.

## Scope rules: a callback's variables are its own

**Decision:** a `var` or `local.x` in a closure declares the name for that closure and the ones inside it, not for the
function's other closures. The rules asked whether the name was declared anywhere in the function, so `target = 1` in
one `it()` passed because another `it()` had `var target`, though it writes the component's variables scope.
`scopedNames` (`internal/lint/closure_tree.go`) holds each name with its closure.

**Effect:** over six open-source projects, 79 findings more, nearly all in specs, and none fewer: 66
`UNUSED_LOCAL_VARIABLE`, 12 `MISSING_VAR` and one `IMPLICIT_SCOPE`.

A closure's parameters are its own too (`closureParams`): `item = 1` after `each( function( item ) {…} )` is reported,
and a callback's `key` read bare is not the argument `key` of the function around it (`ARG_VAR_MIXED`).

**Limit:** a `catch`'s variable counts for the whole function, since it outlives its block. So do the parameters of a
closure in a template, or of an arrow whose end is not found within 512 tokens.

**Tests:** `TestACallbacksVariablesAreItsOwn`, `TestACallbacksParametersAreItsOwn`.

## FUNCTION_TOO_COMPLEX: operators count however they are spelled

Each `if`, `elseif`, `case`, `for`, `while` and `catch` adds one, and so does each choice inside an expression: `and`,
`or`, `&&`, `||`, a ternary's `?` and the elvis `?:`. `a && b` is the branch `a and b` is, and code bases that write the
symbols were measured as simpler than those that write the words. `?.` adds nothing: it is a way to read a member.

It moves many functions over the limit of 10 (in Wheels, 267 findings became 405). The limit stays at CFLint's; a project
that finds it strict sets `SimpleComplexityChecker.maximum`.

## evaluate(), isDefined() and iif(): lint prevents them, nothing works around them

**Rules:** `AVOID_USING_EVALUATE`, `AVOID_USING_ISDEFINED`, `AVOID_USING_IIF`.

**Decision:**
- These functions read a string as code, so what they use cannot be known from the source. The answer is to report the call, not to make every other feature cope with it. All three rules are on by default, as `WARNING`.
- `AVOID_USING_IIF` is clif's own rule. `AVOID_USING_EVALUATE` covers `precisionEvaluate()`. `de()` is used only with the others and has no rule.
- Rename neither changes a name in such a string nor refuses because of one (`isEvaluated`, `internal/parser/rename_walk.go`). It used to refuse for a whole function that called `evaluate()`. The cost: a rename can leave `isDefined( "x" )` or `iif( a, "x", "y" )` with the old name, where lint already reports the line.
- A name in any other string (`structKeyExists( local, "x" )`) still refuses.

**Left as they are:** what already reads these strings keeps doing so (`UNUSED_LOCAL_VARIABLE`, the taint rules). Do not extend it, and add no such handling elsewhere.

**Tests:** `TestFunctionsThatEvaluateAStringAreFlagged`, `TestPlanArgumentRename`, `TestRenameInATagFunction`.
