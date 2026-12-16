# `clif v0.9.0` vs Lucee 7.1.3 Corpus Comparison

Date: 2026-12-08  
Versions compared: `clif v0.9.0` (`tree-sitter-cfml v0.26.47`) vs Lucee `7.1.3.240-RC` (`astFromPath()`, the same engine backing `https://mcp.lucee-services.com/`).

## 1. Performance

### Full corpus scan (`~/corpus`, 14,949 `.cfc`/`.cfm` files)
- **`clif scan ~/corpus`:** **1.75 s**
- **Local Lucee 7.1.3 `astFromPath()` (Docker):** **25.15 s** (~14× slower locally)

### Single-file MCP latency (252-line / 50-function `.cfc`, 5 runs)
| Operation | Min | Median | Max |
|---|---:|---:|---:|
| `clif mcp` `get_outline` (stdio) | 0.0 ms | < 0.1 ms | 0.4 ms |
| `clif mcp` `lookup_docs` (stdio) | 0.0 ms | < 0.1 ms | 0.1 ms |
| `clif parse` (cold CLI process) | 17.4 ms | 19.1 ms | 62.5 ms |
| `mcp.lucee-services.com` `get_lucee_function` (HTTPS) | 547.7 ms | 579.1 ms | 637.5 ms |
| `mcp.lucee-services.com` `parse_cfml_ast` (HTTPS) | 658.1 ms | 721.3 ms | 804.6 ms |

## 2. Full Corpus Parse Agreement (14,949 files)

| Outcome | Files | Share |
|---|---:|---:|
| Both OK | 14,797 | 98.98% |
| Both Error | 29 | 0.19% |
| Lucee OK / `clif` Error | 45 | 0.30% |
| `clif` OK / Lucee Error | 78 | 0.52% |
| **Overall agreement** | **14,826 / 14,949** | **99.18%** |

- **`clif` OK / Lucee Error (78 files):** Mostly Lucee-specific semantic/dialect checks (`Wrong Context` 13×, `Missing ;` 11×, `Syntax Error` 7×, `Attribute [initMethod] is not supported` 2×, `Too many arguments` 2×) or Adobe CF syntax Lucee rejects (such as struct spread `{...a}` and `??=`).

## 3. Function Extraction Parity (300 CFCs, 2,218 Lucee `FunctionDeclaration`s)

- **Matched:** 2,218 / 2,218 (**100.00% recall**, 0 functions missed by `clif`)
- **`clif`-only (256):** Synthesized `accessors="true"` property getters/setters (`get*`/`set*`), which `clif` emits for IDE completion/resolution and Lucee's raw AST does not emit as `FunctionDeclaration` nodes.

## 4. Lucee 7.1.3 Built-in Function Catalog Parity

- **780 / 780 Lucee 7.1.3 BIFs (100%)** are now present in `clif`'s embedded `internal/docs` (the 4 new Lucee 7.1 AI/image functions `aiCreateSession`, `aiInquireSession`, `imageGetPoint`, and `luceeCreateAISession` were added via `docs/retained/`).

## 5. Breakdown of the 45 `Lucee OK / clif ERR` Files

> **Status: Not sure we're going to fix these.**  
> Roughly half are broken HTML/JS or genuine typos in upstream repos that Lucee ignores because it treats non-`cf*` markup as opaque text. The remaining ~12 grammar differences are rare or Lucee-specific edge cases; they are recorded here for reference, and we will only invest in fixing them in `tree-sitter-cfml` if real users hit them in practice.

### Not grammar bugs (~18 files — broken HTML/JS or upstream typos)
- Malformed HTML/JS in `.cfm` / `.js.cfm`: unclosed `</p` (`MuraCMS` `statusmodal.cfm`), `</div` (`Lucee` `Modern.cfc`), `cl<ass="noResults">` (`MuraCMS` `dsp_tab_usage.cfm`), raw JS `<` in `for(var c=0;c<incomingClasses.length;c++)` (`MuraCMS` `.js.cfm`), regex `</?\\w+...>` in JS (`Slatwall`), `<a disabled="disabled" <cfelse>` (`ContentBox`).
- Upstream source typos: `requird any event` (`ColdBox` sample), `requred numeric thisOffset` (`cbi18n`), missing parameter comma `struct persistStruct boolean addToken` (`ContentBox` `CBHelper.cfc`), `var curr = var curr =` (`Lucee` `Zip.cfc`), empty `<cfset />` (`preside-ext-saml2-sso`).

### Known minor grammar gaps (~12 files — low priority / may not fix)
- **Arrow function with `return` body (3 files):** `(s, i) => return { ... }` / `() => return request` (`CommandBox` `ServerService.cfc`, `BoxLang` `LargeMethod.cfc`, `Lucee` `LDEV5184_2.cfc`).
- **Space-separated attributes in `cf*(...)` tag-in-script calls (4 files):** e.g. `cffile(file="...", action="write" output="hello1")`, `cfdirectory(..., name="..." recurse=true)`, `cfimap(...)` (`Lucee` `MailWatcher.cfc`, `DirectoryCopy.cfc`, `Imap.cfc`, `LDEV1606.cfc`).
- **`component` used as a function return type (1 file):** `component function init(...)` (`DocBox` `JSONAPIStrategy.cfc`).
- **`final required` parameter modifier order (1 file):** `function testFunc(final required s)` (`Lucee` `LDEV3671`).
- **Labeled `<cfbreak "outer">` in tag CFML (1 file):** `Lucee` `Jira2659.cfc`.
- **Bodyless `<cfquery sql="...">` (1 file):** `Lucee` `LDEV1750.cfc`.
- **Tag-in-script boolean attribute `silent false { ... }` (1 file):** `Lucee` `LDEV0533.cfc`.
