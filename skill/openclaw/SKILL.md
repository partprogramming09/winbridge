# winremote — Windows Remote Control

> **Inherited from upstream** (`winremote-mcp 0.4.24`). This page describes the original Python server, not WinBridge's
> strict profile. Installing `winremote-mcp` from PyPI, binding `0.0.0.0` or enabling more than nine tools does not apply
> to WinBridge; see [the operating guide](../../docs/guides/operar-winbridge.md).

Control a Windows machine remotely via MCP protocol. 40 tools for desktop automation, system management, file operations, and more.

## Prerequisites

- winremote-mcp running on the target Windows machine
- Network access from OpenClaw host to the Windows machine

## Quick Setup

**On Windows:**
```bash
pip install winremote-mcp
python -m winremote
# Server starts on http://127.0.0.1:8090/mcp (local only)

# For remote access:
python -m winremote --host 0.0.0.0
```

**With authentication (recommended):**
```bash
python -m winremote --auth-key "your-secret-key"
```

**Auto-start on boot:**
```bash
python -m winremote install
```

## OpenClaw Config

Add to `~/.openclaw/openclaw.json`:

```json
{
  "mcp": {
    "servers": {
      "winremote": {
        "type": "streamable-http",
        "url": "http://<windows-ip>:8090/mcp"
      }
    }
  }
}
```

With auth:
```json
{
  "mcp": {
    "servers": {
      "winremote": {
        "type": "streamable-http",
        "url": "http://<windows-ip>:8090/mcp",
        "headers": {
          "Authorization": "Bearer your-secret-key"
        }
      }
    }
  }
}
```

## Available Tools (40)

### Desktop Control
- `Snapshot` — Screenshot + window list (JPEG compressed, multi-monitor support)
- `AnnotatedSnapshot` — Screenshot with numbered labels on clickable elements
- `OCR` — Extract text from screen (pytesseract or Windows built-in)
- `ScreenRecord` — Record screen as GIF (2-10 seconds)
- `Click` — Mouse click at coordinates (left/right/middle, single/double)
- `Type` — Type text at coordinates
- `Scroll` — Scroll at position
- `Move` — Move mouse or drag
- `Shortcut` — Keyboard shortcuts (e.g. "ctrl+c", "alt+tab")
- `FocusWindow` — Bring window to front (fuzzy title match)
- `MinimizeAll` — Show desktop (Win+D)
- `App` — Launch, switch, or resize applications

### System Management
- `Shell` — Execute PowerShell commands (with working directory support)
- `GetSystemInfo` — CPU, memory, disk, network, uptime
- `ListProcesses` — Process list with CPU/memory usage
- `KillProcess` — Kill process by PID or name
- `ServiceList` / `ServiceStart` / `ServiceStop` — Windows service management
- `TaskList` / `TaskCreate` / `TaskDelete` — Scheduled task management
- `EventLog` — Windows event log viewer with level filtering

### File Operations
- `FileRead` / `FileWrite` — Text file read/write
- `FileDownload` / `FileUpload` — Binary file transfer (base64)
- `FileList` — Directory listing with sizes
- `FileSearch` — Glob pattern file search

### Registry
- `RegRead` — Read registry values
- `RegWrite` — Write registry values

### Network
- `Ping` — Ping a host
- `PortCheck` — Check if a port is open
- `NetConnections` — List network connections

### Other
- `GetClipboard` / `SetClipboard` — Clipboard access
- `Notification` — Windows toast notifications
- `LockScreen` — Lock workstation
- `Scrape` — Fetch URL content as markdown
- `Wait` — Pause execution

## Tips

- Use `Snapshot` with `quality=50, max_width=1280` for faster transfers
- Use `AnnotatedSnapshot` to identify UI elements visually — each element gets a red numbered label
- Use `FocusWindow` before `Click`/`Type` to ensure the right window is active
- Chain: `AnnotatedSnapshot` → identify target number → `Click` at its coordinates
- `Shell` supports `cwd` parameter — no need to `cd` first
- `ScreenRecord` with `duration=3, fps=5, max_width=640` for lightweight GIFs
- `OCR` works best with `pip install winremote-mcp[ocr]` (pytesseract)

## WinBridge agent recipes

These recipes exist only in the WinBridge Go agent. The upstream Python server described on this page does not offer them.

- `ui-check` (args `app`, `goal`): focus a window, act with `waitMs` and `snapshot: true`, verify on screen. Always offered.
- `remote-build` (args `job`, `params`): run an allowed job, wait, read the first error. Offered only with jobs enabled.
- `log-debug` (arg `path`): read the end of a log with `ReadFile` and `tail_bytes`. Offered only with `[files]` enabled.
- Every argument is optional: without it the recipe has the agent discover the window, job or newest file; a bare file
  name (`app.log`) is looked up in the readable folders.
- Some clients split command arguments on spaces: quote any value that has spaces (`"Bloc de notas"`, `"A=1 B=2"`).

A job's stdout is also readable as the resource `winbridge://jobs/<id>/log` (last 256 KiB; stderr stays in `JobStatus`).

## Health Check

```bash
curl http://<windows-ip>:8090/health
# {"status":"ok","version":"0.3.0"}
```

## Links

- GitHub: https://github.com/dddabtc/winremote-mcp
- PyPI: https://pypi.org/project/winremote-mcp/
