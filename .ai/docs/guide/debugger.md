# The CFML debugger

_`internal/jdwp`, `internal/cfdebug` and `clif debug` (`cmd/clif/debug*.go`). Issue #524._

## What it relies on in ColdFusion

ColdFusion compiles each template to a JVM class and the debugger leans on three things
about those classes. None is a published API, so each is isolated in one place:

- **Class names start with `cf`.** `index.cfm` becomes `cfindex2ecfm<hash>`, a CFC's
  function `cfUser2ecfc<hash>$funcGETNAME`. The session asks for class-prepare events
  with `ClassMatch "cf*"` (`watchClasses`) and steps with the same filter, which is what
  keeps a step out of the runtime. `coldfusion.*` classes do not match: the pattern is a
  prefix, and they start `co`.
- **`SourceFile` holds the template's path, and the line table holds CFML lines.** So a
  template line is a JVM location with no translation (`classSource`, `findLocations`).
  A JSR-45 SMAP in `SourceDebugExtension` is read as a fallback (`smap.go`), in case a
  build ever maps lines that way; nothing seen so far does. A class whose source is not
  `.cfm`/`.cfc`/`.cfml` is ignored even if its name matches.
- **The page context answers `SymTab_findBuiltinScope(String)`** with a scope that is a
  `java.util.Map`. Every scope read goes through it (`scope` in `eval.go`); the page
  context is found as the frame's `this`, its `pageContext` field, or a frame argument,
  searching outwards (`pageContext`). `LOCAL` and `ARGUMENTS` are first looked for as a
  function frame's own arguments (a class name containing `LocalScope` or
  `ArgumentCollection`). If an Adobe release renames that method, `scope` is the one
  function to change.

Compiled CFML has **no local variable table**, so JVM locals are not how variables are
read; arguments are read by slot from the method signature (`frameArgs`), which needs
none. Values are read by invoking methods in the stopped thread (`invoke`): `entrySet`,
`toArray`, `size`, `get`, `toString`. CF structs and arrays are `Map`s and `List`s, and
struct keys are matched ignoring case, as CFML does.

## Verified on a real server (Adobe ColdFusion 2025, JDK 21)

Run against a live ColdFusion container with `jvm.config` carrying
`-agentlib:jdwp=transport=dt_socket,server=y,suspend=n,address=*:5005`. Breakpoints,
`bt`, `list`, `url`/`form`/`cgi` reads, `dump`, `set`, conditions, stepping across an
include and into a CFC function, `out`, and a catchpoint on `CustomException` all work.
Four things the fixture could not show:

- **`SymTab_findBuiltinScope` answers only the built-in scopes** (URL, FORM, CGI, COOKIE,
  REQUEST, SERVER, CLIENT). `VARIABLES` is the page context's `SymTab_varScope` field and
  page-level `LOCAL` its `localScopeContainer`; `scope` falls back to those fields.
- **The line tables are not in pc order.** Each template's ends with a `line 1` entry for
  its first instructions (pc 13 in a small template), and a statement's own entry follows
  its sub-expression entries. The VM takes a line's range from the table entry after it,
  so a JDWP line step begun on such a line runs to the end of the method: `next` from
  line 1 of an include left the include, skipping line 2. Into and over steps therefore go
  one instruction at a time (`armStep`) and `stepAgain` stops when clif's own sorted lookup
  gives a different line; a method's first instructions have no line and are stepped past.
- **A variable range in the LocalVariableTable can name a slot that holds another type**,
  and one such slot fails the whole `StackFrame.GetValues` with `TYPE_MISMATCH`. `locals`
  falls back to one slot at a time and drops those the VM refuses.
- **Attaching reads every loaded class**: about 14,000 commands for a server holding 8,900
  classes. They go out through 16 workers (`watchClasses`), which took attaching from 8s to
  2s over a Docker port. `--break` breakpoints are set after that, so a request made before
  the "resolved" line is not stopped.
- **A CFC's pseudo-constructor spans the lines of its functions**, so a line inside a
  function with no code of its own looked like a line to move forward. `SetBreakpoint`
  resolves in classes with code on the line first, and a class that would move it is
  skipped once one has it.
- **A query is not a map or list.** `coldfusion.sql.QueryTable` keeps `col_names` and a
  `list` of rows whose `rowData` holds the cells, and `query.go` shows it as a table.

- **A null object reference crashes the JVM.** `ObjectReference.ReferenceType` with object
  ID 0 killed OpenJDK 21's libjdwp (aarch64) with a SIGSEGV in the JDWP listener thread,
  and the whole ColdFusion server with it, instead of answering `INVALID_OBJECT`. clif
  hit it by asking what class a null argument of a frame was. `Conn` now refuses every
  command given a null object (`ErrNullObject`, `TestNullObjectsAreNeverSent`), and
  `pageContext` skips null arguments. Any new command that takes an object ID must keep
  that rule.
- **Custom tags and `cfthread` bodies.** A tag's `attributes`, `caller` and `thistag` are
  keys of its VARIABLES scope; a thread body gets `attributes` among its arguments. `scope`
  looks in both, VARIABLES first.
- **Only one debugger may be attached**, and a stale clif holding the connection makes the
  next attach wait or fail. Kill it before attaching again.

## Locking, and why class loads never take `mu`

`Session` has four locks, taken in this order: `mu` (stopped threads, steps, anything
that invokes a method in the server), then `bpMu` (breakpoints, the set of compiled
classes) or `catchMu` (exception catchpoints), then `cmu` (the class cache). Each
`classInfo` also has its own lock, for its lazily loaded fields.

**A class load can suspend the very thread an evaluation is waiting on.** Invoking
`toString` on a value can load a class; the class-prepare request suspends that thread;
the invoke cannot return until something resumes it. So `classPrepared`, which handles
loads, takes only `bpMu` and `catchMu`, and the event loop runs every event set in its
own goroutine: one blocked handler never stops the next event being handled. A
breakpoint or step hit on the thread being invoked on (`invoking`) is resumed
straight away, not reported.

**Events reach the frontend from one goroutine, never under a lock** (`emit`,
`emitLoop`), so `OnEvent` may call back into the session. A new event must go through
`emit`.

**The JDWP reader never blocks.** Replies are routed by packet id; events go into an
unbounded queue (`Conn.pump`), and are parsed only once the VM's ID sizes are known,
since a VM started with `suspend=y` sends `VMStart` before it answers `IDSizes`
(`TestConnRoutesRepliesAndEvents` sends an event first for that reason).

Objects the debugger is holding (invoke results, strings it created) are pinned with
`DisableCollection` per thread and released when that thread resumes (`pin`,
`releasePins`). A `Variable.Ref` is valid until its thread resumes, as a DAP
`variablesReference` is.

## Tests

`session_test.go` runs a real JVM. `testdata/java` holds classes that play the classes
ColdFusion would compile `testdata/www`'s templates to: each statement sits on the line
of the CFML it stands for, they are compiled with `-g:source,lines` (line numbers, no
local variable table, like ColdFusion's), and the test rewrites their `SourceFile` to
`/srv/www/...` in the constant pool (`rewriteUTF8`), as ColdFusion records it.
`FakePageContext` provides `SymTab_findBuiltinScope`. The tests skip where `javac` is not
on PATH, and take about five seconds.

The fixture lives under `internal/cfdebug/testdata`, not the repository's `testdata/`:
`internal/tsoracle` walks the latter and holds its `.cfm` files to a recorded list.

Edit the Java and the `.cfm` together, and keep them line for line:
`paste <(nl -ba java/cfindex2ecfm1234567.java) www/index.cfm` shows the pairs.

## Not yet

- A Debug Adapter Protocol server over the same `Session`, for the editor extensions.
  The API was shaped for it: `Frames`, `Scope`, `Children` with `Variable.Ref`,
  `Evaluate`, `SetValue`, and `Event`s for `stopped`, `breakpoint` and `exited`.
- Evaluating CFML expressions beyond paths (function calls, arithmetic). Conditions
  compare a path with a literal for that reason.
- Watching a variable for changes, and hit counts as conditions.
