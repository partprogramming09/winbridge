"""Smoke test for the describe-only Docker image: start it over stdio and check the MCP tool catalog.

Usage: python3 tools/smoke_describe_image.py <image>
Exits 0 when the image answers initialize and tools/list with the nine tools and well-formed schemas,
and refuses a tool call; exits 1 with the reason otherwise.
"""

import json
import subprocess
import sys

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
    # The server drops unanswered requests when stdin closes, so wait for each reply before sending the next.
    replies = {}
    try:
        for request in requests:
            proc.stdin.write(json.dumps(request) + "\n")
            proc.stdin.flush()
            while "id" in request and request["id"] not in replies:
                line = proc.stdout.readline()
                if not line:
                    break
                msg = json.loads(line)
                if "id" in msg:
                    replies[msg["id"]] = msg
    finally:
        proc.stdin.close()
        _, stderr = proc.communicate(timeout=60)
    if set(replies) != {1, 2, 3}:
        print(f"expected replies to ids 1-3, got {sorted(replies)}; stderr: {stderr.strip()}", file=sys.stderr)
        return 1

    problems = check_catalog(replies[2].get("result", {}).get("tools", []))
    call = replies[3].get("result", {})
    if not call.get("isError"):
        problems.append("tools/call must be refused with isError in the describe-only image")
    for p in problems:
        print(p, file=sys.stderr)
    if problems:
        return 1
    print(f"ok: server {replies[1]['result']['serverInfo']['name']}, {len(EXPECTED_TOOLS)} tools, tool calls refused")
    return 0


if __name__ == "__main__":
    sys.exit(main())
