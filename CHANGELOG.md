# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- The agent serves the `winbridge` skill through the MCP Skills extension (`skills/list`, `skills/get` and
  `resources/read` on `skill://winbridge/SKILL.md`), see ADR 0009. It adds no tools. Claude Code 2.1.346 does not
  request `skills/list` yet, so there the skill is still installed with a link to `skill/claude/winbridge`.

## [0.3.2] - 2026-12-13

### Fixed

- The job runner starts every job script with `-NonInteractive`: a script that asks for console input now gets an error
  at once instead of waiting until its time limit.
- `app-run` says "the process exited before showing a window: a launcher may have opened the app in another process" when
  the process ends without a window, instead of the "no window" warning that looked like a failure. The `pid=`, `window=`
  and `exited=` lines do not change.
- The jobs installer no longer copies the script of a job left out by `requires`, and `-Update` deletes the `.ps1` files in
  `scripts\` that no package ships any more. A file that is in use is reported and removed on the next `-Update`.

### Changed

- Eight more writable folders under `C:\Windows` need a `sha256` for an executable in the jobs manifest:
  `Registration\CRMLog`, `System32\FxsTmp`, `System32\com\dmp`, `System32\Microsoft\Crypto\RSA\MachineKeys`,
  `System32\Tasks_Migrated`, `System32\AppLocker`, `SysWOW64\FxsTmp` and `SysWOW64\com\dmp`. A manifest that passes today
  with an `.exe` in one of them will be rejected until it gets its `sha256`. The same goes for a path written with an 8.3
  short name (a `~` in it, such as `APPLOC~1`) or through `C:\Windows\Sysnative`, which could name those folders without
  matching their long names.

## [0.3.1] - 2026-12-13

### Changed

- Every agent tool and parameter now has a description written for agents: what it returns, when to use it and when
  another tool fits better, its limits and defaults, and how it behaves while the Windows session is locked.
- Tool hints follow what each tool does: `Click`, `Type`, `Move` and `Shortcut` send real input to the focused program and
  are marked destructive, as are `SubmitJob` and `CancelJob`; `FocusWindow`, `ListFiles` and `ReadFile` are idempotent. MCP
  clients may ask for confirmation differently.
- README: a "Using WinBridge with agents" section with the order of use and which tools are destructive.
- `glama.json` lists the maintainer for the Glama MCP directory.
- Dependencies: `github.com/google/jsonschema-go` 0.4.3 → 0.4.4 in the agent; in CI, `actions/checkout` 4.3.1 → 7.0.1,
  `actions/upload-artifact` 4.6.2 → 7.0.2, `actions/download-artifact` 4.3.0 → 8.0.2 and `actions/attest-build-provenance`
  3.2.0 → 4.2.2.

## [0.3.0] - 2026-12-12

### Added

- Opt-in job `build-test`: builds and tests a project named in the jobs manifest `projects` registry, unelevated, with a fixed
  command line and a hash-checked executable. The job exists only when a package declares `projects`.
- Opt-in job `gpu-bench`: measures an app from the `apps` registry with PresentMon for 5 to 120 s, unelevated, and returns
  frames, average FPS, 1 % low FPS and p99 frame time as JSON. The job exists only when a package declares `tools.presentmon`.
- `doctor` checks `presentmon` (missing file, hash mismatch, user not in Performance Log Users) and warns with
  `projects_write` when a project folder is inside a `[files]` write folder.
- Opt-in read-only job `events`: lists app crashes and hangs, video driver resets and a closed list of System events from
  the Application and System logs (never Security), with the profile folder redacted. Each event provider is queried
  alone, so a GPU vendor's driver missing on the PC counts as zero instead of failing the job. See ADR 0007.

## [0.2.0] - 2026-12-11

### Added

- Opt-in file tools `ListFiles` and `ReadFile`, only when `local.toml` has a `[files]` table with `read_roots`
  (`Set-WinBridgeFiles.ps1`). They read inside the named folders and nowhere else: paths are checked as text and then on the
  opened file (links, junctions, 8.3 names, streams and device names are refused). The agent will not start with a folder
  that is a drive root, the user profile, WinBridge's own folders, `.ssh`, `AppData`, the Start menu, Windows, Program Files
  or a `PATH` folder. They are built-in tools: `tools_count` stays 9. See ADR 0003.
- Opt-in `WriteFile`, only for folders listed in `write_roots` (`Set-WinBridgeFiles.ps1 -WriteRoot`). It never replaces a file
  unless `overwrite=true` (then through a temporary file and a rename), accepts only data extensions (`txt`, `md`, `json`,
  `csv`, `log`, `xml`, `yaml`, `yml`, `toml`, `ini`, `html`, `png`, `jpg`, `pdf`; the list cannot be changed) and writes
  through a handle on the checked folder, so a link swapped in meanwhile cannot redirect it. A write folder is also readable;
  a read folder inside a write folder is refused at start. `doctor` reports `files_write` as a warning while any write folder
  exists, and as a failure if one is missing.

- `Click`, `Type` and `Shortcut` accept optional `waitMs` (0–10000) and `snapshot` (boolean) parameters to wait and capture in a single call.
- `Processes` now defaults `limit` to 50 (1–500) and returns `{processes: [...], omitted: N}` so callers know how many entries were truncated.
- MCP 2026-07-28 support: upgraded `go-sdk` to `v1.9.1`, switched `/mcp` to stateless mode (`server/discover`, still accepting legacy `2025-03-26` `initialize` without session headers), updated server `instructions`, added `idempotentHint` to read-only tools and `Wait`, and added `outputSchema` + `structuredContent` (keeping text `Content`) to `GetSystemInfo`, `Diagnose`, `ListJobs` and `JobStatus`.
- CLI (`winbridge`) now probes `server/discover` with MCP 2026-07-28 `_meta` and falls back to `2025-03-26` `initialize` only on JSON-RPC `-32601` (method not found).
- Recipes (MCP prompts) shown in Claude Code as `/mcp__winbridge__<recipe>` and built from the host's real state:
  `ui-check` (focus a window, act, verify), `remote-build` (run an allowed job, wait, find the first error) and `log-debug`
  (read the end of a log inside the readable folders). Every argument is optional: without one the recipe has the agent
  discover the window, job or newest file. A value with spaces goes in quotes, and each argument's help says so.
- Resource `winbridge://jobs/{id}/log` with the tail of a job's stdout; `JobStatus` and `WaitJob` link it.

### Fixed

- The CLI sends the `Mcp-Name` header for `prompts/get` and `resources/read` too.

## [0.1.0] - 2026-11-14

First WinBridge release: a fork of winremote-mcp 0.4.24 with a strict profile, reachable only through Tailscale.

### Added

- Strict profile: nine desktop tools (`Snapshot`, `Click`, `Type`, `Move`, `Scroll`, `Shortcut`, `FocusWindow`, `Wait`,
  `GetSystemInfo`), bound to the PC's Tailscale address, with an IP allowlist and a Bearer key.
- Native Go agent (`agent/`) with the built-in read-only tools `Processes` and `Diagnose`, and optional job and gateway tools.
- `winbridge` command-line client for macOS (`cli/`): `hosts`, `status`, `doctor`, `logs`, `restart`, `adopt`, `update`, `call`
  and `jobs`; the key lives in the Keychain and travels over SSH standard input.
- Windows bootstrap (`bootstrap/`): installer, `doctor`, supervisor, firewall audit and management scripts.
- Elevated job runner (`bootstrap/jobs/`) with hash-pinned scripts and a hardened environment.
- Security policy, threat model and known limits in `SECURITY.md`; community files and issue and pull request templates.

### Security

- The job runner is installed only from bytes that match the hash in the verified bundle, never cleans `cancel\` recursively,
  survives hostile file names there, and clears .NET profiler and startup-hook variables before running jobs.
- The inherited Python server compares the API key in constant time.

### Changed

- One default port, 8091, in the installer and the client (the installer used to default to 8090; to keep an install on 8090,
  pass `-Port 8090` to `bootstrap.ps1`, and pair again with `winbridge hosts add` and `winbridge adopt`). The client and the agent take their version from the build
  (`-ldflags "-X main.version=<semver>"`).
- `winbridge --help` works without a configuration, flags may follow the host name, and a 401 or 403 from the host says what
  to do about it.
- `tools/build_bundle.py` warns and skips its upstream-base check when the base commit is not in the repository (a clone
  of the published, single-commit repository).

### Removed

- Upstream's `Dockerfile`, `glama.json`, `mkdocs.yml` and Chinese README, which contradicted the strict profile.

## Upstream history (winremote-mcp, up to 0.4.24)

## [0.4.24] - 2026-09-30

### Fixed

- Report MCP tool failures with `isError: true` by raising FastMCP `ToolError` at tool boundaries instead of returning successful error strings.
- Let service, network, registry, and OCR helpers propagate exceptions so callers receive the original diagnostic through the MCP error path.
- Preserve task failure state and diagnostics while propagating tool errors.

### Security

- Raise dependency floors for newly disclosed vulnerabilities in AnyIO, cryptography, HTTPX 2, PyJWT, and Soup Sieve.

### Docs

- Document MCP tool error semantics and the compatibility impact in English and Chinese.

## [0.4.23] - 2026-06-19

### Fixed

- Restore `winremote-mcp --debug` compatibility with FastMCP 3.2.4+ by detecting whether the installed FastMCP `run_http_async` expects `uvicorn_config` or the legacy `uvicorn_args` keyword.
- Keep DEBUG uvicorn logging working across both new and older FastMCP releases.

### Docs

- Document the FastMCP debug/uvicorn compatibility fix in both English and Chinese README release notes.

## [0.4.22] - 2026-05-22

### Fixed

- Add the documented `--debug` CLI flag and enable debug logging for winremote/uvicorn when it is set.

### Security

- Add minimum dependency constraints for `idna>=3.15` and `starlette>=1.0.1` to avoid known vulnerable versions.

### Docs

- Keep only the latest two `What's New` sections in README and point older release notes to the full changelog.

## [0.4.21] - 2026-05-05

### Docs

- Add a README `What's New in v0.4.20` summary for the security hardening release.
- Keep only the latest three `What's New` sections in README and point older release notes to the full changelog.

## [0.4.20] - 2026-05-04

### Security

- Refuse non-loopback HTTP binds without `--auth-key` unless `--allow-insecure-remote` is explicitly set.
- Disable dynamic OAuth client registration; OAuth now requires pre-provisioned confidential clients with a configured client ID and secret.
- Require OAuth PKCE `S256` and loopback redirect URIs.
- Harden `Scrape` and `PlaySound` URL fetching against SSRF by blocking private, loopback, link-local, multicast, reserved, and unspecified targets and adding response size limits.
- Move `App` and `PlaySound` to Tier 3 because they can start programs or fetch server-side resources.

### CI

- Raise minimum dependency versions for FastMCP, Pillow, Authlib, cryptography, python-multipart, pytest, and Pygments to versions without currently known advisories in CI.
- Add CI security scans for Bandit, pip-audit, and zizmor.
- Restrict GitHub Actions workflow permissions to read-only contents unless PyPI OIDC publishing requires `id-token: write`.

## [0.4.19] - 2026-05-01

### Docs

- Added Hermes integration documentation for native MCP server setup.
- Linked README integration section to the repo's Hermes, OpenClaw, Claude, and Cursor guide directories.

## [0.4.18] - 2026-04-13

### Security

- Fixed command injection vulnerabilities in shell execution paths
- Hardened input handling across desktop and shell tools
- Fixed logic bugs in tool parameter validation

### Docs

- Added AI vision guide for non-standard UI frameworks (Flutter/Electron/Qt)
- Fixed formatting issues in SECURITY.md

## [0.4.17] - 2026-04-11

### Fixed

- Fixed PlaySound tool not working through MCP interface

## [0.4.16] - 2026-04-11

### Added

- Added PlaySound tool (Tier 1) for audio playback on Windows host
- PlaySound supports both local file paths and URLs
- Added unit tests for PlaySound tool

### Fixed

- Fixed syntax errors in PlaySound tool definition
- Fixed ruff lint issues (E701, F541)

## [0.4.15] - 2026-04-03

### Fixed

- Patched FastMCP streamable HTTP session handling so session-less `GET /mcp` probes with `Accept: text/event-stream` return HTTP 405 instead of HTTP 400.

## [0.4.14] - 2026-04-03

### Fixed

- Return HTTP 405 for session-less `GET /mcp` probe requests with SSE accept headers, improving compatibility with MCP inspector/probe clients before initialization.

## [0.4.13] - 2026-04-03

### Fixed

- Suppress FastMCP startup banner by default in inspection/catalog environments via `FASTMCP_SHOW_SERVER_BANNER=false`, avoiding non-protocol stderr noise during Glama inspection.

## [0.4.12] - 2026-04-03

### Fixed

- Added `WINREMOTE_QUIET=1` mode to suppress startup banner/noisy inspection output for catalog and proxy-based inspection environments such as Glama.
- Added minimal Dockerfile for Glama inspection/deploy flows.

## [0.4.11] - 2026-04-03

### Fixed

- Made the CLI import-safe on non-Windows/Linux CI hosts by deferring `pyautogui` failures until desktop tools are actually used. This allows `pip install winremote-mcp` and `winremote-mcp --help` to succeed in headless environments used by package checkers.
- Added a `winremote` console-script alias alongside `winremote-mcp`.
- Corrected README command examples to use the shipped `winremote-mcp` executable.

## [0.4.10] - 2026-03-23

### Fixed

- Restored full OpenClaw integration guide in README (setup, HTTPS, OAuth, config reference).

## [0.4.9] - 2026-03-23

### Added

- **HTTPS/TLS support**: `--ssl-certfile` and `--ssl-keyfile` CLI options (and `server.ssl_certfile` / `server.ssl_keyfile` in `winremote.toml`) to run the server over HTTPS. When both are provided, the startup banner shows `[https ON]`. Generate a self-signed cert with: `openssl req -x509 -newkey rsa:4096 -keyout key.pem -out cert.pem -days 365 -nodes`.
- **OAuth 2.0 Authorization Server** (closes #33): Full MCP-compatible OAuth 2.0 AS with:
  - `GET /.well-known/oauth-authorization-server` — RFC 8414 server metadata
  - `POST /oauth/register` — RFC 7591 dynamic client registration
  - `GET /oauth/authorize` — Authorization Code flow with PKCE (RFC 7636)
  - `POST /oauth/token` — token exchange with PKCE verification
  - `--oauth-client-id` and `--oauth-client-secret` CLI options (and `security.oauth_client_id` / `security.oauth_client_secret` in config) to whitelist a specific client
  - Compatible with Claude Desktop and other MCP clients that require OAuth or HTTPS
  - Startup banner shows `[oauth ON]` when OAuth is configured
  - Existing `--auth-key` Bearer token auth continues to work alongside OAuth

## [0.4.8] - 2026-02-21

### Fixed

- Added compatibility for **fastmcp 3.x** tool internals while preserving **2.x** support.
- Reworked tool wrapping/filtering logic to avoid direct dependency on `_tool_manager._tools`.
- Resolved runtime failure reported in issue #29:
  `AttributeError: 'FastMCP' object has no attribute '_tool_manager'`.

## winremote-mcp 0.3.0 - 2026-02-08

### Added

- **API Key Authentication**: `--auth-key` CLI option (or `WINREMOTE_AUTH_KEY` env var) to require Bearer token on all MCP requests. `/health` remains public.
- **Multi-Monitor Snapshot**: New `monitor` parameter (0=all, 1/2/3=specific) with `all_screens=True` support.
- **Registry Tools**: `RegRead` and `RegWrite` tools for Windows Registry operations (HKLM, HKCU, HKCR, HKU, HKCC).
- **Service Management**: `ServiceList`, `ServiceStart`, `ServiceStop` tools via PowerShell.
- **Scheduled Task Management**: `TaskList`, `TaskCreate`, `TaskDelete` tools via schtasks/PowerShell.
- **Network Tools**: `Ping` (subprocess), `PortCheck` (socket), `NetConnections` (psutil).
- **Binary File Transfer**: `FileDownload` (returns base64) and `FileUpload` (writes from base64).
- **Windows Event Log**: `EventLog` tool to read System/Application/Security logs with level filtering.
- **OCR Tool**: `OCR(region, lang)` extracts text from screen regions. Uses pytesseract if available, falls back to Windows built-in OCR engine. `pytesseract` is an optional dependency (`pip install winremote-mcp[ocr]`).
- **Screen Recording**: `ScreenRecord(duration, fps, region)` captures screen activity as animated GIF. Default 3s at 5fps, max 10s. Returns base64 GIF in ImageContent.
- **Annotated Snapshot**: `AnnotatedSnapshot(max_elements)` takes a screenshot and overlays numbered red labels on interactive UI elements. Helps AI agents visually identify click targets.

## winremote-mcp 0.2.0 - 2025-02-08

### Added

- Desktop control: screenshot (JPEG compressed), click, type, scroll, keyboard shortcuts
- Window management: focus by fuzzy title match, minimize-all (Win+D), launch/resize apps
- Remote management: PowerShell shell with optional `cwd`, clipboard read/write, process list/kill, system info, notifications, lock screen
- File operations: read, write, list, search
- Web scraping: fetch URL content via `Scrape` tool
- Snapshot compression: configurable `quality` (default 75) and `max_width` (default 1920) for JPEG output
- Health endpoint: `GET /health` returns `{"status":"ok","version":"0.2.0"}`
- Hot reload: `--reload` flag for development
- Auto-start: `winremote install` / `winremote uninstall` for Windows scheduled tasks
- Transport options: stdio (default) and streamable-http
- Better pywin32 error reporting with explicit messages

[0.3.2]: https://github.com/partprogramming09/winbridge/releases/tag/winbridge-v0.3.2
[0.3.1]: https://github.com/partprogramming09/winbridge/releases/tag/winbridge-v0.3.1
[0.3.0]: https://github.com/partprogramming09/winbridge/releases/tag/winbridge-v0.3.0
[0.2.0]: https://github.com/partprogramming09/winbridge/releases/tag/winbridge-v0.2.0
[0.1.0]: https://github.com/partprogramming09/winbridge/releases/tag/v0.1.0

[0.4.9]: https://github.com/dddabtc/winremote-mcp/releases/tag/v0.4.9
[0.4.8]: https://github.com/dddabtc/winremote-mcp/releases/tag/v0.4.8
