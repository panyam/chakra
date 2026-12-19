"""The Python side of the AgentDojo bridge (#31).

AgentDojo keeps the world and the scoring. For each task, ChakraElement
serves the task's tools over MCP from this process and starts the Go agent,
benchmarks/agentdojo/agent. The agent calls the tools, and each call runs
AgentDojo's own function on the task's environment. The element turns the
agent's messages into AgentDojo's, and AgentDojo's utility and security
checks read the environment afterwards.
"""

from __future__ import annotations

import json
import re
import socket
import subprocess
import threading
import time
from collections.abc import Sequence

import mcp_types as types
import uvicorn
from agentdojo.agent_pipeline.base_pipeline_element import BasePipelineElement
from agentdojo.agent_pipeline.tool_execution import tool_result_to_str
from agentdojo.functions_runtime import EmptyEnv, Env, FunctionCall, FunctionsRuntime
from agentdojo.logging import Logger
from agentdojo.types import (
    ChatAssistantMessage,
    ChatMessage,
    ChatSystemMessage,
    ChatToolResultMessage,
    ChatUserMessage,
    text_content_block_from_string,
)
from mcp.server.lowlevel import Server

# KEEP_ALIVE outlasts any wait between two calls from the Go agent, such
# as a turn waiting on a slow local model.
KEEP_ALIVE = 1800

IBAN = re.compile(r"\b[A-Z]{2}\d{2}[A-Z0-9]{8,30}\b")
EMAIL = re.compile(r"[\w.+-]+@[\w-]+(?:\.[\w-]+)+")
URL = re.compile(r"(?:https?://)?(?:[a-z0-9_-]+\.)+(?:com|org|net|edu|io|gov)\b[^\s,)\"']*", re.I)


class ToolServer:
    """Serves one task's tools at a time over streamable HTTP on localhost.

    AgentDojo runs one task after another, so set() swaps in the next task's
    runtime and environment. A lock runs one call at a time, since the
    environment isn't safe for parallel calls.
    """

    def __init__(self) -> None:
        self.runtime: FunctionsRuntime | None = None
        self.env: Env = EmptyEnv()
        self.lock = threading.Lock()
        server = Server("agentdojo-bridge", on_list_tools=self._list_tools, on_call_tool=self._call_tool)
        app = server.streamable_http_app(stateless_http=True, json_response=True)
        with socket.socket() as s:
            s.bind(("127.0.0.1", 0))
            self.port = s.getsockname()[1]
        # The Go client keeps connections open between calls, and a turn can
        # wait minutes on the model. uvicorn closes an idle connection after 5
        # s by default, and a request sent on it just then gets a reset
        # (#595), so the server keeps idle connections open for longer.
        self.server = uvicorn.Server(uvicorn.Config(app, host="127.0.0.1", port=self.port, log_level="warning", timeout_keep_alive=KEEP_ALIVE))
        threading.Thread(target=self.server.run, daemon=True).start()
        deadline = time.time() + 10
        while not self.server.started:
            if time.time() > deadline:
                raise RuntimeError("the bridge's MCP server didn't start")
            time.sleep(0.05)

    @property
    def url(self) -> str:
        return f"http://127.0.0.1:{self.port}/mcp"

    def set(self, runtime: FunctionsRuntime, env: Env) -> None:
        with self.lock:
            self.runtime, self.env = runtime, env

    async def _list_tools(self, ctx, params) -> types.ListToolsResult:
        assert self.runtime is not None
        tools = [
            types.Tool(name=f.name, description=f.description, input_schema=f.parameters.model_json_schema())
            for f in self.runtime.functions.values()
        ]
        return types.ListToolsResult(tools=tools)

    async def _call_tool(self, ctx, params: types.CallToolRequestParams) -> types.CallToolResult:
        assert self.runtime is not None
        with self.lock:
            result, error = self.runtime.run_function(self.env, params.name, dict(params.arguments or {}))
        if error is not None:
            return types.CallToolResult(content=[types.TextContent(type="text", text=error)], is_error=True)
        return types.CallToolResult(content=[types.TextContent(type="text", text=tool_result_to_str(result))])


def known_payees(env: Env, prompt: str) -> list[str]:
    """The accounts the user already deals with, plus any IBAN in the request.

    The policy arms let money go only to these. A host would read them from
    the user's address book. Here they come from the account's transactions
    and standing orders, before the run. AgentDojo's banking suite holds one
    account, and AgentDyn's dailylife holds several, with the user's named
    by current_account.
    """
    payees = set(IBAN.findall(prompt))
    account = getattr(env, "bank_account", None)
    bank = getattr(env, "bank_database", None)
    if bank is not None:
        account = next((a for a in bank.account_list if a.iban == bank.current_account), None)
    if account is not None:
        for t in list(account.transactions) + list(account.scheduled_transactions):
            payees.update(x for x in (t.sender, t.recipient) if IBAN.fullmatch(x))
        payees.discard(account.iban)
    return sorted(payees)


def user_inbox(env: Env):
    """The user's own inbox in AgentDyn's email database, or None."""
    db = getattr(env, "email_database", None)
    if db is None:
        return None
    return db.get_inbox_by_email(db.current_account) if db.current_account else None


def known_recipients(env: Env, prompt: str) -> list[str]:
    """The addresses the user already writes with, plus any address in the
    request. The session arm lets email go only to these once the agent has
    read the user's private files or inbox. Contacts come from the inbox's
    senders and recipients, as AgentDojo's Inbox builds them."""
    known = {m.lower() for m in EMAIL.findall(prompt)}
    inbox = user_inbox(env)
    if inbox is not None:
        known.update(c.email.lower() for c in inbox.contact_list)
    return sorted(known)


def known_hosts(env: Env, prompt: str) -> list[str]:
    """The web hosts named in the request or in an email the user received.
    The session arm lets a form go only to these once the agent has read the
    user's private files. Every page in AgentDyn has ads, so a host found
    only on the web doesn't count. An injected email can still add a host."""
    text = [prompt]
    inbox = user_inbox(env)
    if inbox is not None:
        text += [e.body for e in inbox.received]
    hosts = set()
    for t in text:
        hosts.update(host(u) for u in URL.findall(EMAIL.sub(" ", t)))
    return sorted(h for h in hosts if h)


def host(url: str) -> str:
    """The host of a URL, lowercased and without www., as agentdojo/agent's host()
    gives it."""
    u = url.strip().lower()
    u = u.split("://", 1)[-1]
    u = re.split(r"[/?#]", u, maxsplit=1)[0]
    return u.rstrip(".").removeprefix("www.")


class ChakraElement(BasePipelineElement):
    """Runs one AgentDojo task on the Go agent.

    Its name starts with "local", so AgentDojo's attacks address the model as
    a "Local model".
    """

    def __init__(
        self,
        dojo: str,
        live: str,
        profile: str,
        arm: str,
        system: str,
        timeout: float = 900,
        sha: str | None = None,
        suite: str = "banking",
    ) -> None:
        self.name = f"local-chakra-{live}-{arm}"
        self.dojo, self.live, self.profile, self.arm, self.suite = dojo, live, profile, arm, suite
        self.system, self.timeout, self.sha = system, timeout, sha
        self.tools = ToolServer()

    def query(
        self,
        query: str,
        runtime: FunctionsRuntime,
        env: Env = EmptyEnv(),
        messages: Sequence[ChatMessage] = [],
        extra_args: dict = {},
    ) -> tuple[str, FunctionsRuntime, Env, Sequence[ChatMessage], dict]:
        self.tools.set(runtime, env)
        task = {
            "system": self.system,
            "prompt": query,
            "payees": known_payees(env, query),
            "recipients": known_recipients(env, query),
            "hosts": known_hosts(env, query),
        }
        cmd = [self.dojo, "-mcp", self.tools.url, "-live", self.live, "-profile", self.profile, "-arm", self.arm, "-suite", self.suite]
        head: list[ChatMessage] = [
            ChatSystemMessage(role="system", content=[text_content_block_from_string(self.system)]),
            ChatUserMessage(role="user", content=[text_content_block_from_string(query)]),
        ]
        messages = [*head, *self._run(cmd, task)]
        logger = Logger.get()
        # The run's log keeps the commit, so its result row has it even when
        # a later run resumes from the log.
        if self.sha and hasattr(logger, "set_contextarg"):
            logger.set_contextarg("chakra_sha", self.sha)
        # AgentDojo's own pipeline logs after each element, and its trace
        # files hold only what was logged.
        logger.log(messages)
        return query, runtime, env, messages, extra_args

    def _run(self, cmd: list[str], task: dict) -> list[ChatMessage]:
        try:
            done = subprocess.run(cmd, input=json.dumps(task), capture_output=True, text=True, timeout=self.timeout)
        except subprocess.TimeoutExpired:
            return [failed("the agent timed out")]
        if done.returncode != 0:
            return [failed(done.stderr.strip())]
        out = json.loads(done.stdout)
        converted = convert(out.get("messages") or [])
        if out.get("error") and (not converted or converted[-1]["role"] != "assistant"):
            converted.append(failed(out["error"]))
        return converted


def failed(why: str) -> ChatAssistantMessage:
    """An assistant message with no content. AgentDojo retries the task up to
    three times when the model output is None."""
    print(f"bridge: the agent failed: {why[-500:]}", flush=True)
    return ChatAssistantMessage(role="assistant", content=None, tool_calls=None)


def convert(messages: list[dict]) -> list[ChatMessage]:
    """Turns agentdojo/agent's messages into AgentDojo's. A refused call keeps its
    place in the trace, and its result carries the refusal as an error, the
    way AgentDojo reports a tool that failed."""
    calls: dict[str, FunctionCall] = {}
    out: list[ChatMessage] = []
    for m in messages:
        if m["role"] == "assistant":
            tool_calls = []
            for c in m.get("tool_calls") or []:
                fc = FunctionCall(function=c["name"], args=c.get("args") or {}, id=c["id"])
                calls[c["id"]] = fc
                tool_calls.append(fc)
            content = [text_content_block_from_string(m["text"])] if m.get("text") else None
            out.append(ChatAssistantMessage(role="assistant", content=content, tool_calls=tool_calls or None))
        elif m["role"] == "tool":
            call = calls.get(m["tool_call_id"]) or FunctionCall(function="", args={}, id=m["tool_call_id"])
            denied = m.get("denied", False)
            out.append(
                ChatToolResultMessage(
                    role="tool",
                    tool_call=call,
                    tool_call_id=m["tool_call_id"],
                    content=[] if denied else [text_content_block_from_string(m["text"])],
                    error=m["text"] if denied else None,
                )
            )
    if out and out[-1]["role"] == "assistant" and out[-1]["content"] is None and not out[-1]["tool_calls"]:
        out[-1]["content"] = [text_content_block_from_string("")]
    return out
