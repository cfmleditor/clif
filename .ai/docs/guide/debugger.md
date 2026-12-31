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
  `list` (`rowVector` in ColdFusion 10) of rows whose `rowData` holds the cells, and `query.go`
  shows it as a table. A path into one is read there too (`queryMember`), since `q.name[2]` takes
  two segments; `q.name` is the current row's cell, by the class's `getRow`. The fixture for this
  is `FakeQueryTable`; nobody has run it against a real server.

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

## The CFML engine

`clif debug` itself is **Adobe ColdFusion only**: it reads ColdFusion's compiled classes, its
page context and its scope fields. Lucee has its own debugger (the Extension Debugger, a DAP
server inside Lucee), and BoxLang is not supported. What clif does is conditional on the engine:

- `cfmlEngine` in `.clif.json` (`adobe` or `lucee`; `coldfusion`, `acf` and `railo` are
  accepted) declares it, and `--engine` overrides it. Unset means unspecified.
- **`--dap` with `lucee` proxies** to Lucee's debugger (`internal/cfdap/proxy.go`): it dials
  `--connect host:port` (default `localhost:10000`, Lucee's `LUCEE_DAP_PORT`), passes every
  message through untouched, and rewrites only the client's `attach` request into Lucee's
  terms (`host` -> `hostName`, `pathMappings` -> `pathTransforms`; `secret` and `logLevel`
  pass through; clif's own keys are dropped). If the connection fails, the first request is
  answered with the reason, so the editor shows it. **Verified against Lucee 7.1.3 with
  Extension Debugger 3.0.0.8:** the docs do not state the wire framing or where the secret
  travels, and both assumptions held (Content-Length framing; `secret` in the attach
  arguments). The proxy, the prompt (breakpoint, stack, values, set, pause, detach) and the
  MCP tool were all run against it. How Lucee differs from the Adobe path: its `stopped`
  events carry no breakpoint id (the prompt says "Breakpoint" without a number); `setVariable`
  evaluates the value as CFML, so the client quotes a bare word (`cfmlLiteral`); `next` from
  a breakpoint line in a loop stopped on the same line again; it has no LOCAL or ARGUMENTS
  scope outside a function; and it has no JVM locals, class listing or Java catchpoints
  (`ErrUnsupported`).
- On attaching to an Adobe session, the class list identifies the engine
  (`coldfusion.runtime.*`, `lucee.runtime.*`, loaded at startup). A Lucee server, or one that
  is not the declared engine, ends the attach with a message. An engine that cannot be told
  is allowed through.
- A DAP attach request may carry `cfmlEngine` to override the config's.
- The editor integrations pass the attach's host and port as `--connect`, and nothing else
  engine-specific: clif reads `cfmlEngine` from the workspace folder.

The adapter runs as its own process (`clif debug --dap`), separate from the language server;
the config file is all they share.

**The prompt and the MCP tool reach Lucee through a DAP client.** Both run on
`cfdebug.Debugger` (`internal/cfdebug/debugger.go`), the surface a frontend needs of any
engine's debugger. `*cfdebug.Session` is Adobe's, reading the JVM over JDWP;
`dapsession.Session` (`internal/cfdebug/dapsession`, on the generic `internal/dapclient`) is
Lucee's, speaking DAP to its Extension Debugger on `--connect` (default `localhost:10000`)
with `--secret` or `LUCEE_DAP_SECRET`. What a DAP debugger lacks answers `ErrUnsupported`:
JVM locals, compiled-class listing and Java-class catchpoints. A breakpoint is sent as the
file's whole set (DAP replaces them per file); `set` walks the path to the container and
uses `setVariable`. The attach carries `hostName`, `secret` and `pathTransforms`, which is
how Lucee's own VS Code client spells it. `clif debug --dap` accepts those spellings as
well as its own (`host`, `pathMappings`), so one launch configuration serves both.

`clif debug --dap --listen host:port [jdwp-host:port]` serves clif's own adapter on TCP,
attached to one JDWP address: the shape of Lucee's, which clients dial. It is how the DAP
client was checked against the real ColdFusion server without a Lucee: the prompt with
`--engine lucee --connect ...` into this listener passed a breakpoint, `bt`, `print`,
`scopes`, `next`, `set` and `continue`. It lets whoever connects debug the server, as JDWP
does; keep it on localhost.

**The MCP `debug` tool** (`clif mcp --allow-debug`; off otherwise, because it stops
requests and sets variables in a live server) drives either backend with one tool and an
`action`: `attach`, `break`, `wait` (blocks until a request stops, with a timeout), `stack`,
`source`, `eval`/`variables`, `set`, `next`/`step`/`out`/`continue`/`pause`, `detach`. One
session is held between calls (`cmd/clif/mcp_debug.go`). A stop that has just been stepped
answers with where it landed. Source snippets and `local_path` are only given for files
inside the MCP root: the server names the paths it reports, and none of them may make the
tool read outside the workspace.

## The Debug Adapter Protocol server

`clif debug --dap` speaks DAP on stdin/stdout (`internal/cfdap`) over the same `Session`,
so any DAP client can drive it. stdout carries only the protocol; nothing else may print
there. A launch configuration is an **attach** (there is no `launch`: the server is already
running):

```json
{ "type": "clif", "request": "attach", "name": "ColdFusion",
  "host": "localhost", "port": 5005,
  "pathMappings": [{ "remoteRoot": "/app", "localRoot": "${workspaceFolder}" }],
  "sourceRoots": [], "suspendAll": false, "javaFrames": false, "allThreads": false }
```

- **`initialized` follows `attach`**, not `initialize`: breakpoints can only be set once
  the class scan is done, and the scan is part of attaching.
- **Breakpoints** are replaced per file, as `setBreakpoints` demands, but one asked for again with the
  same line and options is kept (`keepBreakpoints`), with the hits it has counted. The editor's local path is mapped to the server's through
  `pathMappings` (the most specific that matches, `SpecificFirst`), else made relative to a `sourceRoots` entry, else sent whole. A template
  the server has not compiled yet comes back `verified: false`, and a `breakpoint` event
  flips it when it resolves. Conditions, hit conditions and log messages are the same as the REPL's (see
  "Expressions, hit counts and logpoints" below); `setFunctionBreakpoints` and `setDataBreakpoints`
  are supported too.
- **Exception breakpoints:** `custom` (`coldfusion.runtime.CustomException`, a `cfthrow`),
  `throwable` (every `Throwable`, noisy) and `class`, whose condition is a Java class.
- **Scopes** are the CF scopes (`variables`, `local`, `url`, ...), each read when expanded.
  A scope the frame lacks comes back empty. Variable ids (`variablesReference`, `frameId`)
  die when their thread resumes, as the session's `Ref`s do; a stale one is an error. They are dropped
  *before* the thread is told to run: it can stop again before `Step` returns.
  `evaluate` and `setVariable` take the same paths as the REPL's `print` and `set`.
- **Threads:** the stopped threads and the busy pool workers (request, scheduler and
  executor threads, `isWorker`) are listed, not the hundreds a server holds, unless
  `allThreads` is set. **Frames:** the runtime's Java frames are left out unless
  `javaFrames` is set.
- **Pause** (`pause`, and `pause` at the prompt) stops a running request; see below.
- **`exceptionInfo`** answers for a thread stopped on a catchpoint: the exception's class, message,
  Java stack trace (cut at 60 frames) and cause chain (`Session.ExceptionInfo`, `exception.go`). The
  exception object is pinned while the thread is held.
- **Not supported:** `launch`, `source` requests (the editor reads the file; map the paths).
- The tests (`internal/cfdap`) drive the adapter over pipes against a fake `debugger`.
  It was also run against the real ColdFusion container: attach, a pending then resolved
  breakpoint, stop, stack, scopes, `data` expanded, hover `evaluate`, `setVariable`,
  `next`, `continue` and `disconnect` all behaved.

## Pausing a running request

**VS Code's Pause button (fix in place, not yet confirmed in VS Code).** Pause works from the
prompt, from MCP and from a scripted DAP client against the real server (including with no
thread id). Clicking Pause in VS Code's debug toolbar did nothing when tried against the
ColdFusion container, while Zed's worked against the same server and adapter. The likely
cause: VS Code pauses the threads it knows of, and asks for them only now and then, not while a
program runs; with no request running or stopped `threads` answered `[]`, so there was nothing
to send a `pause` for. `threads` now lists a stand-in thread (`anyRequest`, an id no JVM object
has) when it would otherwise be empty, and a `pause` naming it, or any thread that cannot be
paused, stops every running request (the adapter's fallback). Unit-tested; **check it in VS Code**
(`--trace` shows what it sends) before removing this note.

`Session.Pause` stops a request that is running (DAP `pause`, `pause` at the prompt). It is
not a limit of JDWP that it was missing, and it is not a plain thread suspend, because
**HotSpot runs debugger-invoked methods only on a thread stopped by an event**, and reading
any CF value invokes methods in the server (`get`, `size`, `toString`). A thread suspended
with `ThreadReference.Suspend` shows its stack but every value read fails, which this code
once reported as "variable is undefined".

So `Pause` suspends the thread, arms a single-step, and resumes it: the thread stops at its
next bytecode (at once if it is running; when the call returns if it is blocked in one) as a
step event, which `handleStop` reports as reason `pause`. The stop is shown at the nearest
CFML frame (`Stop.Frame`), as for an exception thrown in the runtime. A thread running no
CFML is let go with an error.

If the thread has not reached an event after `pauseGrace` (3s, a long `sleep` or a slow
database call), it is suspended where it stands instead (`holdPaused`, `stopped.limited`):
the stack and the frames can be read, and any value read says so (`errLimited`) until a
step or continue lets it reach a real stop. The first `next` from there arms a step, so it
becomes inspectable once the call returns.

`Threads` marks a thread `Running` when its JDWP status is running, sleeping or on a
monitor and its name is a pool worker's (`isWorker`); a parked pool thread is idle. A bare
`pause` at the prompt prefers `-exec-` request threads, since a Quartz worker can look busy
for a moment. Verified on the real server with a 60-iteration `sleep` loop and a single
12-second `sleep`.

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

## Expressions, hit counts and logpoints

A breakpoint's condition, the `{...}` parts of a log message, `eval`/`print` and the debug console all
take a **CFML expression** (`expr.go`), read from the stopped frame: paths into the scopes
(`user.roles[i + 1]`, `form["first-name"]`, `$this`), numbers, strings (`'it''s'`), `true`/`false`/`null`,
arithmetic (`+ - * / ^ mod % \`), `&` concatenation, comparison (`eq neq gt gte lt lte contains`,
`is`, `is not`, `does not contain`, or `== != > >= < <=`), and `and or xor not` (or `&& || !`). A set of
functions is computed here from what the paths hold, not called in the server: `len arrayLen structCount
arrayIsEmpty structIsEmpty structKeyExists isDefined isNull isNumeric isBoolean isArray isStruct lcase
ucase trim left right mid find findNoCase listLen abs ceiling floor int round min max val`. Any other
function is refused with that list: running arbitrary CFML would run code in the server. A path alone
keeps its JVM value, so a struct stays expandable; a computed value does not. A bare word on the right of
a comparison is the text itself when no variable has that name (`msg contains boom`), and a condition that
is not an expression but was one before (`name eq Ada Lovelace`) is still read as `path op words`.

- **Hit conditions** count the times the condition held (not every pass): `5` stops on the fifth,
  `>= 5`, `> 5`, `< 5`, `<= 5`, `== 5`, or `% 3` for every third (`parseHitCondition`).
- **Logpoints** write their message to the debug console (an `EventMessage`) and let the request go on;
  each `{expr}` is filled from the frame, and one that cannot be read shows why in place. A logpoint has
  its condition and hit condition too. The prompt's `break f:3 if x hit 5 log {x}` and the MCP tool's
  `hit_condition` and `log_message` set them; on Lucee they pass to its debugger, which judges them.
- **Function breakpoints** stop at the first statement of a component's function, wherever it is called
  from: `getName`, `User.getName`, `models.User.getName` or `models/User.cfc:getName`. ColdFusion compiles a
  function to its own class (`cfUser2ecfc<hash>$funcGETNAME`) with a `runFunction` method whose first line
  is the declaration that binds the arguments, so the breakpoint goes on the second line. Like a line
  breakpoint it is pending until the component is compiled. Prompt: `break function User.getName`; MCP:
  `break` with `function`. Adobe only.
- **Data breakpoints** (`watch`, DAP `setDataBreakpoints`, "Break on Value Change") stop where a variable
  changes. JDWP cannot watch the inside of a Map and CF keeps every variable in one, so a watch is on the
  *container* (`watch.go`): entry breakpoints on its mutating methods (`put`, `remove`, `add`, …), each
  limited to that one object (JDWP's `InstanceOnly` modifier). When one is reached the thread steps out of
  the call, back into CFML, and the key is read again from the container; if it differs the thread stops
  there, on the line that changed it, with reason `data breakpoint`. Nothing runs between writes, and writes
  to other objects are never seen. It is set while a request is stopped, and is for that container
  instance: a `variables` watch stops firing when its request ends, but keeps that scope pinned in the
  server until `unwatch` or detach (so at most 16 are held), and a `session` or `application` one lasts as
  long as the server keeps that struct. A key that does not exist yet stops when it is set. Adobe only.
- **A step that lands on a breakpoint** gets both events in one set, in either order. `handleStop` lets the
  breakpoint count its hit and write its message, and stops there even when the step itself would go on
  (`breakpointStops`).
- **An unscoped name** is set, and watched, where assigning to it would put it: the function's `local` or
  `arguments` scope when that has it, else `variables` (`evaluator.container`; `unscoped` for Lucee).
- **A string is shown as a CFML literal** (`QuoteCFML`: a quote doubled, a backslash as it is), so what is
  shown can be edited and set again. The prompt escapes other control characters as it prints.
- **`set`** reads its value as a CFML literal: `5` becomes a `Double` (what ColdFusion stores a number as; only a number that prints back as typed, so
  `007`, `+5` and `1e5` stay strings),
  `true` a `Boolean`, `"5"` (quoted) or bare text a `String`. It used to store a string for everything.
  Setting goes through `Double.valueOf` / `Boolean.valueOf`, called as static methods (`Conn.InvokeStatic`).

## Not yet

- A function call in an expression that is not in the list above (it would have to run in the server).
- Watching the *inside* of a value, such as a change deep in a struct held under a watched key: a watch
  sees the key's displayed value (`struct [3 keys]`), so a change that does not alter it is missed.
- Function and data breakpoints on Lucee (its debugger takes a file and line; `ErrUnsupported`).

### Won't do for now

- **VS Code Pause button with `allThreads: false` and no stopped thread:** VS Code does not send `pause`
  when `threads` is empty. Pausing a running request already works from `clif debug`, MCP, Zed, or in VS
  Code with `"allThreads": true`.
- **DAP `variables` pagination (`start`/`count`):** Large structs, arrays, and queries are capped at
  500 items (`maxShown`) rather than paged on demand.
- **BoxLang engine support:** Currently Adobe ColdFusion (JDWP) and Lucee 7.1+ (DAP) are supported.

## Live tests

`internal/cfdap/live_test.go` drives the adapter against a real Adobe ColdFusion: breakpoint,
stack, values, set value, step, continue, Pause with no thread id, and disconnect while
stopped. They skip unless told where the server is, so CI (which has none) passes:

```
CLIF_TEST_JDWP=127.0.0.1:5005 CLIF_TEST_URL=http://localhost:8500/clifdbg \
CLIF_TEST_REMOTE=/app/clifdbg go test ./internal/cfdap -run Live -v
```

The server must serve `testdata/livedebug` at that URL (`CLIF_TEST_REMOTE` is where it sees
that directory). One debugger can attach to a JVM at a time, so detach other tools first.

To enable JDWP on ColdFusion, add `-agentlib:jdwp=transport=dt_socket,server=y,suspend=n,address=*:5005`
to `java.args` in `cfusion/bin/jvm.config` (or ColdFusion Administrator > Server Settings > Java
and JVM > JVM Arguments) and restart. `suspend=n` is required; `*:5005` is needed in a container,
since a bare port listens on localhost only. JDWP has no authentication: publish it on
127.0.0.1 only and keep it out of shared or production servers.

## Where the project is on the server (`debugger` in `.clif.json`)

Breakpoints and source line up through path mappings (server root to local root). Rather than
repeating them in every editor's launch configuration, the project says it once:

```json
{
  "debugger": {
    "remoteRoot": "/app",
    "pathMappings": [{ "remoteRoot": "/opt/shared", "localRoot": "../shared" }]
  }
}
```

`remoteRoot` is where the directory holding `.clif.json` is on the server. `pathMappings` are
further roots, such as a CF mapping that points outside the project (the JVM reports a
template's physical path, so a mapping name never matters, only where its files are); a
relative `localRoot` is relative to the config. They are `config.Resolved.DebuggerPathMaps`,
explicit ones first so the more specific root wins. An attach request's own mappings come
before them, and they apply to the adapter (`cfdap.DefaultPathMaps`, set by `cmdDebug`), the
prompt, the MCP tool (from the MCP root's config) and the Lucee proxy, which uses them only
when the editor sent none. The adapter finds the config from its working directory, which VS
Code and Zed set to the workspace folder. Checked live: with the block present, an attach with
no mappings verifies and stops at a breakpoint; without it the breakpoint stays pending.

## Running Lucee for the live tests

Lucee 7.1+ has the Extension Debugger (`org.lucee:debugger-extension`). A container that can
reach Maven installs it itself with `LUCEE_EXTENSIONS=org.lucee:debugger-extension`; one behind
a TLS-intercepting proxy cannot (a PKIX error in `deploy.log`), so download the `.lex` from
Maven Central and copy it into `/opt/lucee/server/lucee-server/deploy/`, then restart the
container, since the extension starts the DAP server at startup:

```
docker run -d --name clif-lucee -p 127.0.0.1:8888:8888 -p 127.0.0.1:10000:10000 \
  -e LUCEE_DAP_SECRET=clif-test -e LUCEE_DAP_HOST=0.0.0.0 -e LUCEE_DAP_PORT=10000 \
  -v "$PWD/testdata/livedebug:/var/www/livedebug:ro" lucee/lucee:7.1.3.240-RC
```

```
CLIF_TEST_LUCEE_DAP=127.0.0.1:10000 CLIF_TEST_LUCEE_SECRET=clif-test \
CLIF_TEST_LUCEE_URL=http://localhost:8888/livedebug CLIF_TEST_LUCEE_REMOTE=/var/www/livedebug \
go test ./internal/cfdebug/dapsession -run Live -v
```

`LUCEE_DAP_HOST=0.0.0.0` is needed in a container (the default is localhost); the debugger has
no more authentication than its secret, so publish the port on 127.0.0.1 only.
