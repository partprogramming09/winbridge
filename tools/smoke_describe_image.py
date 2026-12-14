"""Smoke test for the describe-only Docker image: start it over stdio and check the MCP tool catalog.

Usage: python3 tools/smoke_describe_image.py <image>
Exits 0 when the image answers initialize and tools/list with the nine tools and well-formed schemas,
and refuses a tool call; exits 1 with the reason otherwise.
"""

import json
import queue
import subprocess
import sys
import threading

EXPECTED_TOOLS = {
    "Snapshot",
    "Click",
    "Type",
    "Move",
    "Scroll",
    "Shortcut",
    "FocusWindow",
    "Wait",
    "GetSystemInfo",
}
REPLY_TIMEOUT_S = 30
DESCRIBE_ONLY_TEXT = "this image only describes the tools"
HINTS = ("readOnlyHint", "destructiveHint", "idempotentHint", "openWorldHint")


def check_catalog(tools: list) -> list[str]:
    problems = []
    names = {t.get("name") for t in tools}
    if names != EXPECTED_TOOLS:
        missing, extra = sorted(EXPECTED_TOOLS - names), sorted(names - EXPECTED_TOOLS)
        problems.append(f"tool names differ: missing {missing}, extra {extra}")
    for tool in tools:
        name = tool.get("name")
        if not tool.get("description"):
            problems.append(f"{name}: empty description")
        schema = tool.get("inputSchema") or {}
        if schema.get("type") != "object":
            problems.append(f"{name}: inputSchema type is {schema.get('type')!r}, want 'object'")
        props = schema.get("properties") or {}
        missing = set(schema.get("required") or []) - set(props)
        if missing:
            problems.append(f"{name}: required names properties that do not exist: {sorted(missing)}")
        for prop, spec in props.items():
            if not spec.get("description"):
                problems.append(f"{name}.{prop}: property has no description")
        annotations = tool.get("annotations") or {}
        absent = [h for h in HINTS if h not in annotations]
        if absent:
            problems.append(f"{name}: annotations lack {absent}")
    return problems


def pump(stream, lines: queue.Queue) -> None:
    """Copies each stdout line into the queue, then an empty string at end of file."""
    for line in stream:
        lines.put(line)
    lines.put("")


def main() -> int:
    if len(sys.argv) != 2:
        print(__doc__, file=sys.stderr)
        return 2
    requests = [
        {
            "jsonrpc": "2.0",
            "id": 1,
            "method": "initialize",
            "params": {
                "protocolVersion": "2025-06-18",
                "capabilities": {},
                "clientInfo": {"name": "smoke", "version": "0"},
            },
        },
        {"jsonrpc": "2.0", "method": "notifications/initialized"},
        {"jsonrpc": "2.0", "id": 2, "method": "tools/list"},
        {"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": {"name": "GetSystemInfo", "arguments": {}}},
    ]
    proc = subprocess.Popen(
        ["docker", "run", "-i", "--rm", "--network", "none", sys.argv[1]],
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    )
    lines: queue.Queue = queue.Queue()
    # A reader thread lets every wait have a deadline: a silent container fails the check instead of hanging CI.
    threading.Thread(target=pump, args=(proc.stdout, lines), daemon=True).start()
    replies, problems = {}, []
    try:
        # The server drops unanswered requests when stdin closes, so wait for each reply before sending the next.
        for request in requests:
            proc.stdin.write(json.dumps(request) + "\n")
            proc.stdin.flush()
            while "id" in request and request["id"] not in replies:
                try:
                    line = lines.get(timeout=REPLY_TIMEOUT_S)
                except queue.Empty:
                    problems.append(f"no reply to {request['method']} within {REPLY_TIMEOUT_S} s")
                    break
                if not line:
                    break
                try:
                    msg = json.loads(line)
                except json.JSONDecodeError:
                    problems.append(f"stdout line is not JSON-RPC: {line.strip()[:200]!r}")
                    continue
                # Requests and notifications from the server carry a method; only responses answer ours.
                if "id" in msg and "method" not in msg:
                    replies[msg["id"]] = msg
            if problems:
                break
    finally:
        proc.stdin.close()
        try:
            _, stderr = proc.communicate(timeout=REPLY_TIMEOUT_S)
        except subprocess.TimeoutExpired:
            proc.kill()
            _, stderr = proc.communicate()
    if problems or set(replies) != {1, 2, 3}:
        problems.append(f"expected replies to ids 1-3, got {sorted(replies)}; stderr: {stderr.strip()}")
        return report(problems)

    init = replies[1].get("result") or {}
    if not init.get("serverInfo", {}).get("name"):
        problems.append(f"initialize failed: {replies[1].get('error')}")
    tools = (replies[2].get("result") or {}).get("tools", [])
    problems += check_catalog(tools)
    call = replies[3].get("result") or {}
    text = " ".join(c.get("text", "") for c in call.get("content", []))
    if not call.get("isError") or DESCRIBE_ONLY_TEXT not in text:
        problems.append(f"tools/call must be refused with the describe-only message, got {call or replies[3]}")
    if problems:
        return report(problems)
    print(f"ok: server {init['serverInfo']['name']}, {len(tools)} tools, tool calls refused")
    return 0


def report(problems: list[str]) -> int:
    for p in problems:
        print(p, file=sys.stderr)
    return 1


if __name__ == "__main__":
    sys.exit(main())
