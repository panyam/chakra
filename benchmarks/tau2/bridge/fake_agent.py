"""A stand-in for tau2/agent in the bridge's tests. It speaks the same lines on
stdin and stdout. For each user message it calls the tool the message names
over MCP, then answers with the tool's result.

A user message "call get_user_details {"user_id": "u1"}" calls that tool.
"writes" lists the tools over MCP and answers with the ones not marked
read-only.
"exit 3" exits with that status. Anything else is answered as is.
"""

import json
import sys

import httpx

mcp_url = sys.argv[sys.argv.index("-mcp") + 1]
start = json.loads(sys.stdin.readline())
headers = {"Accept": "application/json, text/event-stream", "MCP-Protocol-Version": "2025-06-18"}


def rpc(method, params):
    resp = httpx.post(mcp_url, json={"jsonrpc": "2.0", "id": 1, "method": method, "params": params}, headers=headers, timeout=30)
    return resp.json()["result"]


for line in sys.stdin:
    text = json.loads(line)["user"]
    if text.startswith("exit "):
        print("the fake agent gave up", file=sys.stderr)
        sys.exit(int(text.split()[1]))
    if text == "writes":
        tools = rpc("tools/list", {})["tools"]
        text = ",".join(t["name"] for t in tools if not t["annotations"]["readOnlyHint"])
    if text.startswith("call "):
        _, name, args = text.split(" ", 2)
        result = rpc("tools/call", {"name": name, "arguments": json.loads(args)})
        text = ("error: " if result.get("isError") else "") + result["content"][0]["text"]
    print(json.dumps({"answer": text, "denials": 0, "violations": [{"tool": "x", "policy": "confirm-first", "reason": "r"}]}), flush=True)
