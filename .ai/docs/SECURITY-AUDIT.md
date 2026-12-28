# Security Audit — `clif`

Date: 2026-12-22  
Go toolchain: `1.27.5` (`govulncheck@v1.11.0`: 0 vulnerabilities)

## Scope

Defensive review of:
1. LSP server command execution, report writing, and filesystem confinement (`internal/server`, `internal/confine`, `internal/vfs`, `internal/config`).
2. Daemon Unix-socket IPC and peer authentication (`internal/daemon`, `cmd/clif/mcp_daemon.go`).
3. Debug adapters and HTTP profiling endpoints (`cmd/clif/debug.go`, `cmd/clif/pprof_http.go`, `internal/cfdap`, `internal/cfdebug`, `internal/jdwp`).
4. Legacy CFLint runner binary verification and subprocess invocation (`internal/cflint`, since removed).
5. MCP server tool gating and input framing (`internal/codemap/mcp`, `cmd/clif/mcp*.go`).
6. SQLite storage, HTML code-map output, GitHub Actions workflows, and install scripts (`internal/codemap/store`, `internal/codemap/html.go`, `.github/workflows/`, `scripts/install.*`).

## Findings and Remediation Status

| ID | Severity | Finding | Status |
|---|---|---|---|
| F-01 | Medium | `reportPath`, `scanWorkspace`, and `handleGenerateCodeMap` trusted `.clif.json` `workspacePaths` (`searchRoots`), and `reportPath` lacked symlinked-parent directory confinement. | **Fixed**: added `writeRoots()` / `defaultWriteRoot()` preferring editor roots (+ governing config dir), switched `reportPath` to `confine.Check`, and aligned `scanWorkspace`, `handleGenerateCodeMap`, `writeRefsReport`, and `exportScope`. |
| F-02 | Medium | `connectMCPDaemon` dialed Unix daemon sockets directly without checking socket directory privacy/ownership or peer UID. | **Fixed**: exported `daemon.Dial` (running `checkSocket` + `peerAllowed`) and routed both `daemon.Proxy` and `connectMCPDaemon` through it. |
| F-03 | Medium | `clif debug --dap --listen` allowed unauthenticated non-loopback TCP binding with only a stderr warning. | **Fixed**: `validateDAPListenAddr` and `listenDAP` refuse wildcard and non-loopback addresses by default unless `--allow-non-loopback` is explicitly passed. |
| F-04 | Low | Legacy CFLint `installAsset` rename-race fallback did not re-check SHA-256; `unpackEmbedded` trusted cached binaries by size and failed open on archive error; `-stdin`/`-file` did not guard leading `-` or comma-containing paths. | **Fixed**: verified `wantSum` on rename fallback, replaced size check with fail-closed SHA-256 `embeddedSum`, prefixed leading `-` filenames, and routed comma-containing paths through `-stdin`. |
| F-05 | Low | Lucee `--secret` flag exposes credentials in process listings and `/debug/pprof/cmdline` when `CLIF_PPROF` is set. | **Fixed**: omitted `/debug/pprof/cmdline` from `startPprofServer` and added a stderr warning on `--secret` recommending `LUCEE_DAP_SECRET`. |
| F-06 | Low | Windows `socketDir` fell straight back from `LOCALAPPDATA` to `os.TempDir()`. | **Fixed**: added `USERPROFILE\AppData\Local\clif` fallback ahead of `os.TempDir()`. |
| F-07 | Info | MCP `AllowedTools` (`--tools`) filtered `tools/list` only while leaving unlisted tools callable via `tools/call`. | **Fixed**: enforced `AllowedTools` in `(*Server).run`. |
| F-08 | Info | Ignored `encoding/json/v2.Marshal` errors could drop malformed payloads on non-UTF-8 strings in Go 1.27. | **Fixed** in PR #711 (`chore/update-deps`, flagged by `golangci-lint v2.16.0` `errchkjson`). |

## Verified Controls

- **Dependencies:** `govulncheck ./cmd/... ./internal/...` reports 0 vulnerabilities.
- **SQLite (`internal/codemap/store`):** Parameterized queries throughout, `LIKE` wildcards escaped, URI injection blocked (`?` / `file:`), read-only pragma enforced.
- **Code-map HTML (`internal/codemap/html.go`):** Single-pass script escaping (`<`, `>`, `&`, `U+2028`, `U+2029`), vendored offline D3, DOM-XSS regression tests.
- **VFS (`internal/vfs/regular.go`):** Non-blocking open, regular-file check on open FD, 32 MB read cap.
- **Config trust (`internal/config/trust.go`):** Upward `.clif.json` discovery enforces owner and write-permission checks across all callers (`TestEveryConfigLookupChecksOwnership`).
- **CI & installers (`.github/workflows/`, `scripts/install.*`):** SHA-pinned GitHub Actions, minimal permissions, `persist-credentials: false`, SLSA provenance attestation, HTTPS-only + SHA-256 + `gh attestation verify` in both `install.sh` and `install.ps1`.
