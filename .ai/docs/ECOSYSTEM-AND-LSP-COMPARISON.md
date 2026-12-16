# `clif` vs LSP 3.17 Spec, Mainstream LSPs, and CFML Ecosystem Tooling

Date: 2026-12-16
Baseline: `clif v0.9.4+` (`tree-sitter-cfml v0.26.47`), `cfmleditor 0.8.1`, `zed-cfml v0.2.38`.

---

## 1. LSP 3.17 Specification Coverage (`clif` vs Spec & Mainstream LSPs)

`clif` implements **37 LSP 3.17 methods** in `internal/server/handler.go`, placing it well ahead of every other CFML-family language server and close to mainstream reference LSPs (`gopls`, `rust-analyzer`, `typescript-language-server`).

### Implemented in `clif v0.9.1`
| Category | Methods |
|---|---|
| **Document & workspace sync** | `didOpen`, `didChange`, `didClose`, `didSave`, `workspace/didChangeConfiguration`, `workspace/configuration` (server → client), `workspace/didChangeWorkspaceFolders`, `workspace/didChangeWatchedFiles`, `workspace/willRenameFiles`, `workspace/didCreateFiles`/`didDeleteFiles`/`didRenameFiles` |
| **Navigation** | `declaration`, `definition`, `typeDefinition` (bundled framework stubs served as `workspace/textDocumentContent`, 3.18), `implementation`, `references`, `documentSymbol`, `workspace/symbol` (+ `resolve`), `documentLink` (+ `resolve`) |
| **Hierarchies** | `prepareTypeHierarchy`, `typeHierarchy/supertypes`, `typeHierarchy/subtypes`, `prepareCallHierarchy`, `callHierarchy/incomingCalls`, `callHierarchy/outgoingCalls` |
| **Editing & intelligence** | `completion` (+ `resolve`), `hover`, `signatureHelp`, `inlayHint` (+ `resolve`), `inlineValue`, `inlineCompletion` (3.18), `prepareRename`, `rename`, `codeAction` (+ `resolve`), `codeLens` (+ `resolve`), `workspace/executeCommand` |
| **Formatting** | `formatting`, `rangeFormatting`, `rangesFormatting` (3.18), `onTypeFormatting` |
| **Visual & structural UX** | `documentHighlight`, `foldingRange`, `selectionRange`, `linkedEditingRange`, `semanticTokens/full`, `semanticTokens/full/delta`, `semanticTokens/range`, `documentColor`, `colorPresentation` |
| **Diagnostics** | Pull diagnostics (`textDocument/diagnostic`, `workspace/diagnostic`, with `workspace/diagnostic/refresh`) for clients that take them, push diagnostics (`textDocument/publishDiagnostics`) otherwise, for parse errors, structure diagnostics, native lint rules, CFLint, and opt-in `UNRESOLVED` |
| **Protocol** | `$/cancelRequest`, `$/setTrace` and `$/logTrace`, `window/workDoneProgress/cancel` |

### Not yet implemented from LSP 3.17 (comparison vs `gopls` / `rust-analyzer` / `tsserver`)
| LSP 3.17 Capability | Value for CFML | Notes |
|---|---|---|
| **`textDocument/moniker` / `notebookDocument/*`** | N/A | Cross-repo LSIF/SCIP linking and Jupyter notebooks; not relevant to CFML today. |

---

## 2. CFML / Lucee / BoxLang / RustCFML Ecosystem Comparison

| Tool / Project | Runtime / Lang | LSP Methods | Formatter | Linter | Debugger | MCP / AI | Editors / Scope |
|---|---|---|---|---|---|---|---|
| **`clif v0.9.1`** | Go + C (`tree-sitter-cfml`), single native binary | **37** (near-full LSP 3.17) | Built-in (`format`, range, on-type) | Native rules + embedded CFLint + `UNRESOLVED` | **Adobe CF (JDWP)** + **Lucee 7.1+ (DAP proxy/client)** + expressions, hit counts, logpoints, function/data BPs, `exceptionInfo` | Built-in local stdio MCP (code map, resolver, lint, format, `--allow-debug`) | VS Code (`cfmleditor`), Zed (`zed-cfml`), JetBrains (`IntelliLucee`), Neovim, CLI |
| **`boxlang-lsp` (`bx-lsp`)** | Java (LSP4J + BoxLang runtime) | **15** (`definition`, `typeDefinition`, `implementation`, `references`, `hover`, `completion`, `signatureHelp`, `documentSymbol`, `workspace/symbol`, `formatting`, `codeLens`, `codeAction`, `executeCommand`, `semanticTokens`, push diagnostics) | Built-in (`boxlang format`) | `.bxlint.json` | BoxLang JDP debugger (via `vscode-boxlang`) | None in `bx-lsp` | VS Code (`vscode-boxlang`); BoxLang + CFML compat |
| **Adobe ColdFusion Builder** | Proprietary Java | VS Code IntelliSense + navigation + refactoring (closed) | Basic | **Security Code Analyzer** (SQLi/XSS/CSRF) | Adobe CF JDWP debugger | None | VS Code only; Adobe CF only; includes **Server Panel** & **RDS** |
| **Lucee 7 (`mcp.lucee-services.com` + Extension Debugger)** | Java (Lucee 7.1+) | None (no LSP; single-file `astFromPath()`/`astFromString()`) | None | None | Native Lucee 7.1+ DAP server (`org.lucee:debugger-extension`) | Hosted HTTP MCP (`parse_cfml_ast`, `query_cfml_ast`, Lucee docs/recipes) | Any MCP/DAP client; Lucee 7+ only |
| **RustCFML (`RustCFML/RustCFML`)** | Rust (native binary + Wasm) | **None** | **None** | **None** | Observability only (OTLP, Prometheus, `--profile` CPU flamegraphs; no DAP) | None | Runtime/interpreter/web server (no IDE tooling crates yet) |
| **IntelliLucee (`quetwo/intellilucee`)** | Kotlin / Java (JetBrains plugin) | **Consumes `clif`** | Via `clif` / IntelliJ | Via `clif` | Direct Lucee DAP client (line BPs, path mappings UI) | Auto-registers `clif mcp` + `mcp.lucee-services.com` in JetBrains Air | JetBrains IDEs; adds wizards, ORM/REST scaffolding, CFDocs browser, graph UI |
| **CFLint / CFFormat** (legacy standalone) | Java / Rust+Python | None | CFFormat only | CFLint only | None | None | CLI / legacy integrations (largely superseded by `clif`) |

---

## 3. Detailed Takeaways by Project

### `boxlang-lsp` (`ortus-boxlang/boxlang-lsp`)
- **Where `clif` is ahead:** Much broader LSP 3.17 surface (`rename`, `callHierarchy`, `typeHierarchy`, `inlayHints`, `foldingRange`, `selectionRange`, `linkedEditingRange`, `documentHighlight`, `rangeFormatting`, `onTypeFormatting`, `documentLink`, `documentColor`), zero-JVM native startup (~19 ms cold CLI, <0.1 ms stdio MCP), built-in MCP server + SQLite code map, and Adobe CF + Lucee runtime debugging.
- **Where `boxlang-lsp` differs / leads:** Uses BoxLang's actual compiler AST directly (exact semantic parity for `.bx`/`.bxs`/`.bxm`), includes a mini Undertow dev server ("Run Web Server" / "Run File") in `vscode-boxlang`, and targets BoxLang first.

### Adobe ColdFusion Builder (VS Code)
- **Where `clif` is ahead:** Open-source, multi-editor (VS Code, Zed, JetBrains, Neovim), multi-engine (Adobe CF + Lucee), standalone CI CLI (`lint`, `check`, `unresolved`, `format`, `graph`, `mcp`), fast native binary, and richer breakpoint/expression/MCP debugging.
- **Where Adobe CF Builder has unique features:** Built-in **Security Code Analyzer** (taint analysis for SQLi/XSS/CSRF), **Server Management Panel** (start/stop/logs), and **RDS** (remote file/datasource browser).

### Lucee 7 (`mcp.lucee-services.com` & Extension Debugger)
- **Complementary rather than competing:** `clif` proxies/drives Lucee 7.1+'s Extension Debugger over DAP. On our 14,949-file `~/corpus` benchmark (see `.ai/docs/LUCEE-CORPUS-COMPARISON.md`), `clif scan` is ~14× faster than local Lucee `astFromPath()` (1.75 s vs 25.15 s) and 3–4 orders of magnitude faster than `mcp.lucee-services.com` over HTTPS (<0.1 ms vs ~720 ms), with 99.18% raw parse agreement, 100% function extraction recall, and 99.5% Lucee 7.1.3 BIF catalog coverage.

### RustCFML (`RustCFML/RustCFML`)
- **Different layer of the stack:** RustCFML is an alternative zero-JVM CFML **runtime and compiler** (`cfml-compiler`, `cfml-vm`, `cfml-codegen`, `cfml-stdlib`, `cfml-qoq`, `cfml-worker`, `wasm`), not an LSP or editor toolset. It has no LSP, DAP debugger, formatter, or linter crates. `clif` could serve as an editor LSP for RustCFML projects today.

### IntelliLucee (`quetwo/intellilucee`)
- **Built on `clif`:** Downloads `cfmleditor/clif` for LSP and MCP, and layers JetBrains-specific IDE UX on top (project wizard, ORM/REST scaffolding, CFDocs browser panel, visual dependency graph view, GUI path-mapping table, auto-MCP registration).

---

## 4. Highest-Value Future Gaps to Consider

Ranked by practical impact if we want to push `clif` + `cfmleditor` even further:

### Recently Closed (since 2026-12-09)
- **Framework routing presets & declarative routers:** Default `routes` for `coldbox`, `fw1`, and `wheels` presets (`internal/config/frameworks.go`), plus ColdBox `Router.cfc`, Taffy `@taffy_uri`, and native CFML `rest="true" restpath="..."` parsing in both the LSP (`clif.resolveRoute`) and the `clif routes` CLI (including `--match`).
- **Security-focused native lint rules:** Static security & CFML compatibility rules (`internal/lint/rules_security.go` + 11 opt-in rules in `11019b50`) and intra-procedural taint tracking (`0def322a`), narrowing the gap with Adobe CF Builder's Security Code Analyzer.
- **Lucee 7.1.3 BIF catalog parity (100%):** Added the 4 missing Lucee 7.1 AI/image BIFs (`aiCreateSession`, `aiInquireSession`, `imageGetPoint`, `luceeCreateAISession`) to `docs/retained/` and regenerated `internal/docs`.
- **Suppression audit lint rules (`UNUSED_SUPPRESSION`, `MISPLACED_SUPPRESSION`):** Opt-in post-pass rules flagging stale ignores, `<cfquery>`-level `CFQUERYPARAM_REQ` ignores, and `<cfoutput>`-level ignores hiding multiple findings.

### Remaining Gaps
1. **VS Code MCP auto-registration in `cfmleditor`:** Register `clif mcp` automatically via VS Code's MCP provider API (matching IntelliLucee's JetBrains Air integration).
2. **Live VS Code parity verification:** Complete the 11 side-by-side manual checks in `.ai/docs/CFMLEDITOR-LIVE-PARITY-CHECKLIST.md`.
3. **Long-tail resolution provenance & workspace scope rules:** Remaining strict corpus unknown-receiver families (Mura/Masa, Wheels, ContentBox) and returned query column inference for `<cfloop query>`.
